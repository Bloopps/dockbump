package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Bloopps/dockbump/internal/config"
	"github.com/Bloopps/dockbump/internal/dockerx"
	"github.com/Bloopps/dockbump/internal/notify"
	"github.com/Bloopps/dockbump/internal/paths"
	"github.com/Bloopps/dockbump/internal/registry"
	"github.com/Bloopps/dockbump/internal/stacks"
	"github.com/Bloopps/dockbump/internal/textutil"
)

// Connexion à un registre privé : trouver les images que dockbump ne peut pas lire, demander un compte et un jeton (init, add, edit,
// login), vérifier qu'ils suffisent, puis les ranger dans le config.json de l'outil, comme `docker login`. Le jeton n'est jamais
// affiché, ni donné en argument d'une commande.

// imageFinder : ce que la connexion demande à un registre. false : image inconnue, ou privée (il ne dit pas laquelle des deux).
type imageFinder interface {
	Available(image string) (bool, error)
}

const (
	registryWait    = 10 * time.Second // au-delà, on continue sans la réponse : `check` dira ce qui manque
	registryWorkers = 16
)

// readable demande si ces images peuvent être lues : seulement leur existence, rien n'est téléchargé. Une image dont le registre n'a pas
// répondu dans le temps donné est absente du résultat.
func readable(f imageFinder, images []string, wait time.Duration) map[string]bool {
	type answer struct {
		image     string
		ok, known bool
	}
	todo, answers, stop := make(chan string, len(images)), make(chan answer, len(images)), make(chan struct{})
	defer close(stop)
	for _, img := range images {
		todo <- img
	}
	close(todo)
	for range min(registryWorkers, len(images)) {
		go func() {
			for img := range todo {
				select {
				case <-stop:
					return
				default:
				}
				ok, err := f.Available(img)
				answers <- answer{img, ok, err == nil}
			}
		}()
	}
	out := map[string]bool{}
	limit := time.NewTimer(wait)
	defer limit.Stop()
	for range images {
		select {
		case a := <-answers:
			if a.known {
				out[a.image] = a.ok
			}
		case <-limit.C:
			return out
		}
	}
	return out
}

// appImages : une application et les images de ses services suivis, chacune une fois.
type appImages struct {
	app    string
	images []string
}

// imagesOf : les images d'une application, sans les services écartés ni ceux que follows refuse.
func imagesOf(st *stacks.Stack, follows func(service string) bool) appImages {
	a := appImages{app: st.Name}
	for _, s := range st.Services {
		if _, ok := registry.ParseRef(s.Image); ok && s.Excluded == "" && s.Problem == "" && follows(s.Name) && !slices.Contains(a.images, s.Image) {
			a.images = append(a.images, s.Image)
		}
	}
	return a
}

// followedImages : les images des applications suivies par le fichier de réglages. all : aussi celles des services en mode « Ignorer », que
// `check` montre encore.
func followedImages(ch *config.Choices, detected []*stacks.Stack, all bool) []appImages {
	var out []appImages
	for _, st := range detected {
		if c := ch.Stack(st.Name); c != nil {
			out = append(out, imagesOf(st, func(n string) bool {
				return !slices.Contains(c.Ignorer, n) && (all || ch.Resolve(st.Name, n).Mode != "manual")
			}))
		}
	}
	return out
}

func hostOf(image string) string {
	r, _ := registry.ParseRef(image)
	return r.Host
}

// allImages : les images de ces applications, chacune une fois ; host "" : de tous les registres.
func allImages(apps []appImages, host string) []string {
	var out []string
	for _, a := range apps {
		for _, img := range a.images {
			if (host == "" || hostOf(img) == host) && !slices.Contains(out, img) {
				out = append(out, img)
			}
		}
	}
	return out
}

// readableNow : ce que dockbump peut lire avec les connexions qu'il a déjà. local : les images illisibles qui ne viennent d'aucun registre ;
// elles ne sont pas dans got, aucune connexion n'y changerait rien.
func readableNow(env *Env, p paths.Paths, run dockerx.Runner, images []string) (got map[string]bool, local []string) {
	got = readable(env.Registry(registry.DockerConfigCreds(p.DockerConfig)), images, registryWait)
	for _, img := range images {
		if ok, known := got[img]; known && !ok && builtHere(run, img) {
			local = append(local, img)
			delete(got, img)
		}
	}
	return got, local
}

// builtHere : l'image a été construite sur ce serveur (Docker 29 et plus le dit ; avant, la détection des applications a déjà écarté celles
// qui n'ont aucune empreinte de registre). De même pour une image absente du serveur dont le nom ne cite aucun registre.
func builtHere(run dockerx.Runner, image string) bool {
	built, missing := dockerx.Origin(run, image)
	return built || missing && hostOf(image) == "docker.io"
}

func without(images, local []string) []string {
	return slices.DeleteFunc(slices.Clone(images), func(img string) bool { return slices.Contains(local, img) })
}

// loginNeed : un registre, et les applications dont il refuse des images.
type loginNeed struct {
	host         string
	apps, images []string
	unsure       bool // login : le registre n'a pas répondu pour toutes les images
}

// needsOf : les connexions qui manquent à ces applications, d'après ce qui a pu être lu.
func needsOf(got map[string]bool, apps []appImages) []*loginNeed {
	var out []*loginNeed
	for _, a := range apps {
		for _, img := range a.images {
			if ok, known := got[img]; ok || !known {
				continue
			}
			host := hostOf(img)
			i := slices.IndexFunc(out, func(n *loginNeed) bool { return n.host == host })
			if i < 0 {
				i, out = len(out), append(out, &loginNeed{host: host})
			}
			if n := out[i]; !slices.Contains(n.apps, a.app) {
				n.apps = append(n.apps, a.app)
			}
			if n := out[i]; !slices.Contains(n.images, img) {
				n.images = append(n.images, img)
			}
		}
	}
	return out
}

// what : « l'image de blog », « les images de blog et d'agenda ».
func (n *loginNeed) what() string {
	var of []string
	for _, a := range n.apps {
		if strings.ContainsAny(a[:min(1, len(a))], "aeiou") {
			of = append(of, "d'"+a)
		} else {
			of = append(of, "de "+a)
		}
	}
	if k := len(of) - 3; k > 1 {
		of = append(of[:3], fmt.Sprintf("de %d autres applications", k))
	}
	last := len(of) - 1
	list := strings.Join(of[:last], ", ")
	if last > 0 {
		list += " et "
	}
	return plural(len(n.images), "l'image ", "les images ") + list + of[last]
}

// question : ce qui manque ; saved : des comptes sont proposés.
func (n *loginNeed) question(saved bool) []string {
	var out []string
	switch {
	case len(n.images) > 0:
		what := []rune(n.what())
		out = []string{strings.ToUpper(string(what[:1])) + string(what[1:]) +
			plural(len(n.images), " est privée, ou introuvable sur ", " sont privées, ou introuvables sur ") + n.host + "."}
	case n.unsure:
		out = []string{n.host + " n'a pas répondu : l'accès à ses images n'a pas pu être vérifié."}
	default:
		return []string{"dockbump lit déjà les images de " + n.host + ". Le compte choisi remplacera l'actuel."}
	}
	if saved {
		out = append(out, "Quel compte voulez-vous utiliser ?")
	}
	return out
}

func (n *loginNeed) problem() string {
	return "dockbump ne peut pas lire " + n.what() + " : " +
		plural(len(n.images), "elle est privée, ou introuvable sur ", "elles sont privées, ou introuvables sur ") + n.host + "."
}

// loginNote : dans la liste des applications, ce que le suivi de l'une d'elles demandera, en room colonnes au plus (0 : sans limite) si
// une des formes y tient. Le registre reste lisible le plus longtemps possible.
func loginNote(needs []*loginNeed, room int) string {
	images := 0
	var hosts []string
	for _, n := range needs {
		images, hosts = images+len(n.images), append(hosts, n.host)
	}
	to := "connexion à " + strings.Join(hosts, " et ")
	forms := []string{plural(images, "image privée", "images privées") + " : " + to + " nécessaire", to + " nécessaire", to, "connexion nécessaire"}
	for _, f := range forms {
		if room <= 0 || visible(f) <= room {
			return f
		}
	}
	return forms[len(forms)-1]
}

// login : une connexion à enregistrer. from : le compte du serveur où elle a été trouvée ("" : saisie).
type login struct{ host, user, pass, from string }

// tokenLike : un jeton GitHub, GitLab ou Docker Hub saisi à la place du nom du compte.
var tokenLike = regexp.MustCompile(`(?i)^(gh[a-z]_|github_pat_|glpat-|dckr_)`)

// account : le nom du compte, à afficher. "" : inconnu, ou un jeton a été mis à sa place (il n'est jamais affiché).
func (l login) account() string {
	if l.user == "<token>" || tokenLike.MatchString(l.user) { // « <token> » : ce que Docker écrit quand il ne garde pas le nom
		return ""
	}
	return textutil.CleanText(l.user, 60)
}

// where : « ghcr.io, compte exemple ».
func (l login) where() string {
	if name := l.account(); name != "" {
		return l.host + ", compte " + name
	}
	return l.host
}

// offers : les comptes proposés, par leur nom seul. D'où vient une connexion n'est dit que si deux ont le même nom.
func offers(saved []login) []reply {
	var out []reply
	for i, l := range saved {
		o := reply{label: cmp.Or(l.account(), "Compte enregistré")}
		if slices.ContainsFunc(slices.Delete(slices.Clone(saved), i, i+1), func(x login) bool { return x.account() == l.account() }) {
			if o.note = "connexion de " + textutil.CleanText(l.from, 32); l.from == "" { // saisie avant de revenir en arrière
				o.note = "connexion saisie"
			}
		}
		out = append(out, o)
	}
	return out
}

// saveLogin range la connexion dans le config.json de l'outil (600, dossier 700), à côté de celles qui y sont déjà.
func saveLogin(p paths.Paths, l login) error {
	path := filepath.Join(p.DockerConfig, "config.json")
	failed := func(err error) error {
		return errors.New("La connexion à " + l.host + " n'a pas pu être enregistrée dans " + path + " : " + textutil.CleanText(err.Error(), 200))
	}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return failed(err)
	}
	owner, _ := os.Stat(path)
	out, err := registry.WithLogin(raw, l.host, l.user, l.pass)
	if err != nil {
		return failed(err)
	}
	if err := os.MkdirAll(p.DockerConfig, 0o700); err != nil {
		return failed(err)
	}
	if err := notify.WriteSecretFile(path, string(out)); err != nil {
		return failed(err)
	}
	if owner != nil { // un dossier choisi avec DOCKER_CONFIG peut appartenir à un autre compte, qui doit encore lire son fichier
		if st, ok := owner.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
			_ = os.Chown(path, int(st.Uid), int(st.Gid)) // au mieux : le fichier reste lisible par root
		}
	}
	return nil
}

// tokenHelp : quel jeton créer, et où.
func tokenHelp(host string) []string {
	switch host {
	case "ghcr.io":
		return []string{"Créez un jeton classique GitHub avec un seul droit, read:packages (lecture seule) :",
			"https://github.com/settings/tokens/new?scopes=read:packages"}
	case "docker.io":
		return []string{"Créez un jeton personnel avec le droit « Repo Read-only », dans les réglages de votre compte Docker :", "https://app.docker.com/"}
	case "registry.gitlab.com":
		return []string{"Créez un jeton d'accès personnel GitLab avec un seul droit, read_registry (lecture seule)."}
	}
	return []string{"Un jeton en lecture seule suffit. Si ce registre n'en propose pas : le mot de passe du compte."}
}

func accountHelp(host string) string {
	switch host {
	case "ghcr.io":
		return "Votre nom d'utilisateur GitHub."
	case "docker.io":
		return "Votre nom d'utilisateur Docker Hub."
	}
	return "Votre nom d'utilisateur sur " + host + "."
}

// badAccount, badToken : pourquoi la saisie ne peut pas convenir ("" : rien à redire). Elle n'est jamais répétée.
func badAccount(v string) string {
	if len(v) > 200 || strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r == ':' || r == 0x7f }) {
		return "Un nom d'utilisateur ne contient ni espace ni « : »."
	}
	return ""
}

func badToken(v string) string {
	if len(v) > secretMax || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "Ce jeton est trop long, ou contient un caractère interdit."
	}
	return ""
}

// connector pose la question de connexion et vérifie la réponse.
type connector struct {
	env  *Env
	p    paths.Paths
	run  dockerx.Runner
	pal  palette
	pr   *prompter
	log  func(string)
	step progress
	// en revenant sur la question : back, Échap mène à la précédente ; kept, later, la réponse déjà donnée
	back  bool
	kept  *login
	later bool
}

// saved : les connexions à ce registre déjà enregistrées par `docker login` sur le serveur, pour l'utilisateur qui a lancé sudo, puis
// pour root. Lues seulement quand la question se pose ; celle que dockbump a déjà n'est pas proposée.
func (c *connector) saved(host string) []login {
	type pair struct{ user, pass string }
	u, w := registry.DockerConfigCreds(c.p.DockerConfig)(host)
	seen := []pair{{}, {u, w}}
	var out []login
	for _, account := range []string{c.env.Getenv("SUDO_USER"), "root"} {
		home := ""
		if account != "" {
			home = c.env.HomeDir(account)
		}
		if home == "" {
			continue
		}
		user, pass := registry.DockerConfigCreds(filepath.Join(home, ".docker"))(host)
		if k := (pair{user, pass}); !slices.Contains(seen, k) {
			seen, out = append(seen, k), append(out, login{host, user, pass, account})
		}
	}
	return out
}

// check vérifie une connexion : elle doit donner accès à au moins une image de plus (ou renouveler le jeton du même compte), sans en retirer
// aucune. left : celles qui restent illisibles. L'erreur est une phrase à montrer.
func (c *connector) check(l login, images []string) (left []string, err error) {
	before, local := readableNow(c.env, c.p, c.run, images)
	images = without(images, local)
	after := readable(c.env.Registry(func(host string) (string, string) {
		if host != l.host {
			return "", ""
		}
		return l.user, l.pass
	}), images, registryWait)
	if len(after) < len(images) {
		return nil, errors.New(l.host + " n'a pas répondu. Réessayez dans quelques minutes.")
	}
	var lost []string
	current, _ := registry.DockerConfigCreds(c.p.DockerConfig)(l.host)
	gained := current == l.user
	for _, img := range images {
		switch {
		case after[img]:
			gained = gained || !before[img]
		case before[img]:
			lost = append(lost, img)
		default:
			left = append(left, img)
		}
	}
	switch {
	case len(left)+len(lost) == len(images), len(left) > 0 && !gained:
		return nil, errors.New("Connexion refusée par " + l.host + ", ou ce compte n'a pas accès à ces images. Rien n'a été enregistré.")
	case len(lost) > 0:
		return nil, errors.New("Ce compte ne donne pas accès à toutes les images que dockbump lit déjà : " + someImages(lost) +
			". Utilisez un compte qui peut toutes les lire. Rien n'a été enregistré.")
	}
	return left, nil
}

// someImages : quelques images, puis combien d'autres.
func someImages(images []string) string {
	var out []string
	for _, img := range images[:min(3, len(images))] {
		out = append(out, textutil.CleanText(img, 80))
	}
	if k := len(images) - len(out); k > 0 {
		out = append(out, fmt.Sprintf("et %d de plus", k))
	}
	return strings.Join(out, ", ")
}

// field fait saisir une ligne hors des écrans ; "" : rien. bad dit pourquoi une saisie ne convient pas.
func (c *connector) field(in *secretInput, bad func(string) string) (string, error) {
	p := c.pal
	c.log("")
	c.log(p.title(in.title, ""))
	c.log("")
	for _, t := range in.text {
		for _, l := range wrapWords(t, textWidth(p.width)) {
			c.log(p.bar(l))
		}
	}
	c.log(p.bar(p.dim("Entrée : revenir au choix précédent")))
	c.log("")
	for {
		read, question := c.pr.ask, "   "+in.label+" : "
		if !in.shown {
			read, question = func(q string) (string, error) { return c.pr.hidden(c.env, q) }, "   "+in.label+" (saisie masquée) : "
		}
		v, err := read(question)
		if err != nil {
			return "", err
		}
		v = strings.TrimSpace(v)
		if v == "" {
			return "", nil
		}
		why := bad(v)
		if why == "" {
			return v, nil
		}
		c.log(p.bar(p.warn("⚠") + " " + why))
	}
}

// inputs : les deux écrans d'un nouveau compte.
func (c *connector) inputs(host string) (account, token *secretInput) {
	return &secretInput{step: c.step, label: "Compte", title: "Compte pour " + host, text: []string{accountHelp(host)}, hint: "nom d'utilisateur", empty: "valider", shown: true, back: true},
		&secretInput{step: c.step, label: "Jeton", title: "Jeton d'accès à " + host, text: append(tokenHelp(host), "La saisie est masquée."), hint: "jeton", empty: "valider", back: true}
}

// typed : un compte et un jeton saisis hors des écrans. nil : retour au choix.
func (c *connector) typed(host string) (*login, error) {
	account, token := c.inputs(host)
	user, err := c.field(account, badAccount)
	if err != nil || user == "" {
		return nil, err
	}
	pass, err := c.field(token, badToken)
	if err != nil || pass == "" {
		return nil, err
	}
	return &login{host: host, user: user, pass: pass}, nil
}

// typedScreens : la même saisie dans des cadres, jusqu'à une connexion qui fonctionne. Une réponse refusée se corrige sur place : le nom du
// compte n'est pas à refaire. Échap revient du jeton au compte, puis au choix (nil).
func (c *connector) typedScreens(host string, all []string) (l *login, left []string, err error) {
	account, token := c.inputs(host)
	mark := c.env.shown
	for {
		user, err := c.screen(account, badAccount, "Saisissez le nom du compte. Échap revient au choix précédent.")
		if err != nil || user == "" {
			return nil, nil, err
		}
		account.buf = user // proposé d'avance si l'on y revient
		typing := c.env.shown
		for {
			pass, err := c.screen(token, badToken, "Saisissez le jeton. Échap revient au nom du compte.")
			if err != nil {
				return nil, nil, err
			}
			if pass == "" {
				break
			}
			l := &login{host: host, user: user, pass: pass}
			left, err := c.check(*l, all)
			if err == nil {
				return l, left, nil
			}
			c.env.rewind(typing) // la ligne « vérification… », remplacée par le résultat
			token.warn = err.Error()
		}
		c.env.rewind(mark)
	}
}

// screen fait saisir une ligne dans un cadre ; "" : Échap. Une saisie vide ou qui ne convient pas se corrige sur place.
func (c *connector) screen(in *secretInput, bad func(string) string, none string) (string, error) {
	mark := c.env.shown
	for {
		in.done = false
		if err := c.env.AskSecret(c.pal, in); errors.Is(err, errBack) {
			in.warn = ""
			return "", nil
		} else if err != nil {
			return "", err
		}
		v := strings.TrimSpace(in.buf)
		in.buf = ""
		if in.warn = bad(v); v == "" {
			in.warn = none
		}
		if in.warn == "" {
			return v, nil
		}
		c.env.rewind(mark)
	}
}

// ask pose la question pour un registre jusqu'à une connexion qui fonctionne, ou skip (« Plus tard » : nil). all : toutes les images suivies
// de ce registre, que la connexion devra lire. Rien n'est écrit ici.
func (c *connector) ask(n *loginNeed, all []string, skip reply) (*login, error) {
	p, saved, cur := c.pal, c.saved(n.host), 0
	if c.kept != nil {
		cur = slices.IndexFunc(saved, func(l login) bool { return l.user == c.kept.user && l.pass == c.kept.pass })
		if cur < 0 {
			saved, cur = slices.Insert(saved, 0, *c.kept), 0
		}
	}
	start := c.env.shown
	for {
		mark := c.env.shown
		q := &choice{step: c.step, back: c.back, label: "Connexion", title: "Connexion à " + n.host, text: n.question(len(saved) > 0)}
		q.opts = append(offers(saved), reply{label: "Ajouter un compte"}, skip)
		if q.cur = cur; c.later {
			q.cur = len(q.opts) - 1
		}
		c.later, cur = false, 0
		if !p.tty {
			c.log("")
		}
		if err := q.ask(c.env, p, c.pr, c.log); err != nil {
			return nil, err
		}
		if q.cur == len(q.opts)-1 {
			return nil, nil
		}
		var l *login
		known := q.cur < len(saved)
		if !known && p.tty && c.env.AskSecret != nil {
			c.env.rewind(mark) // « Ajouter un compte » n'est pas encore une réponse
			l, left, err := c.typedScreens(n.host, all)
			if err != nil {
				return nil, err
			}
			if c.env.rewind(start); l == nil {
				continue
			}
			c.accepted(n, *l, left)
			return l, nil
		}
		if known {
			l = &saved[q.cur]
			if p.tty {
				c.log(" " + p.dim("· "+padRight(q.label, labelWidth)+"vérification…"))
			}
		} else {
			var err error
			if l, err = c.typed(n.host); err != nil {
				return nil, err
			}
			if l == nil {
				if p.tty { // ni ce choix ni le compte déjà saisi ne restent à l'écran
					c.env.rewind(mark)
				}
				continue
			}
		}
		left, err := c.check(*l, all)
		if p.tty { // le résultat remplace la réponse, le compte saisi et l'échec d'avant
			c.env.rewind(start)
		}
		if err != nil {
			p.para(p.warn("⚠")+" ", err.Error(), nil, c.log)
			if known {
				saved = slices.Delete(slices.Clone(saved), q.cur, q.cur+1)
			}
			continue
		}
		c.accepted(n, *l, left)
		return l, nil
	}
}

// accepted dit ce que la connexion permet de lire, et ce qui reste illisible.
func (c *connector) accepted(n *loginNeed, l login, left []string) {
	p := c.pal
	switch {
	case p.tty:
		for _, line := range p.answered("Connexion", l.where()+", vérifiée") {
			c.log(line)
		}
	case len(left) == 0 && len(n.images) > 0:
		p.para(p.ok("✓")+" ", "Connexion réussie : "+n.what()+plural(len(n.images), " est lisible.", " sont lisibles."), nil, c.log)
	default:
		p.para(p.ok("✓")+" ", "Connexion réussie.", nil, c.log)
	}
	if len(left) > 0 {
		p.para(p.warn("⚠")+" ", "Ce compte ne peut pas lire : "+someImages(left)+".", nil, c.log)
	}
}

// later : la connexion reste à faire, avec la commande qui la demandera.
func (n *loginNeed) later(p paths.Paths) (text, command string) {
	return n.problem() + " Pour vous connecter :", paths.LoginCmd(p.DockerConfig, n.host)
}

// offerLogins, après l'ajout d'applications : la connexion aux registres dont dockbump ne peut pas lire les images. ask faux (script,
// --yes) : aucune question, seulement la commande.
func offerLogins(env *Env, p paths.Paths, run dockerx.Runner, detected []*stacks.Stack, added []string, ask bool, log func(string)) {
	ch, err := env.LoadChoices(p.Config)
	if err != nil {
		return // vient d'être relu : au pire, `check` dira ce qui manque
	}
	all := followedImages(ch, detected, true)
	apps := slices.DeleteFunc(slices.Clone(all), func(a appImages) bool { return !slices.Contains(added, a.app) })
	pal := newPalette(env)
	c := &connector{env: env, p: p, run: run, pal: pal, pr: newPrompter(env), log: log}
	c.pal.flat, c.pal.task = true, "connexion"
	got, _ := readableNow(env, p, run, allImages(apps, ""))
	for _, n := range needsOf(got, apps) {
		if ask {
			if l, err := c.ask(n, allImages(all, n.host), reply{label: "Plus tard"}); err == nil && l != nil {
				if err := saveLogin(p, *l); err != nil {
					log(pal.failure(err.Error()))
				} else {
					log(pal.success("Connexion à " + n.host + " enregistrée."))
				}
				continue
			}
		}
		text, command := n.later(p)
		log(pal.caution(text + "\n  " + command))
	}
}

// loginCmd connecte dockbump à un registre : au terminal, la question ; sinon le compte puis le jeton, un par ligne sur l'entrée standard.
func loginCmd(env *Env, g globals, sub subArgs, log func(string)) (int, error) {
	host, ok := registry.HostOf(sub.names[0])
	if !ok { // la valeur n'est pas répétée : un jeton a pu être collé là
		return 0, usagef("Nom de registre non valide\nExemple : sudo dockbump login ghcr.io")
	}
	p := toolPaths(env, g)
	if err := trusted(env, g, p); err != nil {
		return 0, err
	}
	ch, err := env.LoadChoices(p.Config)
	if err != nil {
		return 0, err
	}
	only := map[string]bool{}
	for _, s := range ch.Stacks {
		only[s.Name] = true
	}
	var detected []*stacks.Stack
	run := env.NewRunner(g.dryRun, log)
	if len(only) > 0 {
		if detected, err = env.Detect(run, only); err != nil {
			return 0, err
		}
	}
	pal := newPalette(env)
	apps := followedImages(ch, detected, true)
	images := allImages(apps, host)
	got, local := readableNow(env, p, run, images)
	if images = without(images, local); len(images) == 0 {
		log(pal.failure("Aucune application suivie n'utilise une image de " + host + ". Rien n'a été enregistré."))
		return 1, nil
	}
	need := &loginNeed{host: host, unsure: len(got) < len(images)}
	for _, n := range needsOf(got, apps) {
		if n.host == host {
			need = n
		}
	}
	if user, pass := registry.DockerConfigCreds(p.DockerConfig)(host); user == "" && pass == "" && len(need.images) == 0 && len(got) == len(images) {
		log(pal.success("Les images de " + host + " sont lisibles sans connexion. Il n'y a rien à faire."))
		return 0, nil
	}
	c := &connector{env: env, p: p, run: run, pal: pal, pr: newPrompter(env), log: log}
	c.pal.flat, c.pal.task = true, "connexion"
	var l *login
	if env.IsTerminal(env.Stdin) {
		if l, err = c.ask(need, images, reply{label: "Annuler"}); err != nil || l == nil {
			log(" Rien n'a été modifié.")
			return 1, nil
		}
	} else {
		if l, err = pipedLogin(env, host); err != nil {
			return 0, err
		}
		left, err := c.check(*l, images)
		if err != nil {
			return 0, err
		}
		c.accepted(need, *l, left)
	}
	if g.dryRun {
		log("Simulation : la connexion n'a pas été enregistrée.")
		return 0, nil
	}
	if err := saveLogin(p, *l); err != nil {
		return 0, err
	}
	msg := "Connexion à " + host + " enregistrée."
	if len(need.apps) > 0 {
		msg += "\nPour rechercher les nouvelles versions maintenant :\n  sudo dockbump check " + strings.Join(need.apps, " ")
	}
	log(pal.success(msg))
	return 0, nil
}

// pipedLogin lit le compte puis le jeton sur l'entrée standard.
func pipedLogin(env *Env, host string) (*login, error) {
	var got [2]string
	for i := range got {
		line, err := env.reader().ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		got[i] = strings.TrimSpace(line)
	}
	if got[0] == "" || got[1] == "" {
		return nil, errors.New("Le compte puis le jeton sont attendus sur l'entrée standard, un par ligne.")
	}
	if why := cmp.Or(badAccount(got[0]), badToken(got[1])); why != "" {
		return nil, errors.New(why)
	}
	return &login{host: host, user: got[0], pass: got[1]}, nil
}

// ── dans init ──

// followedImages : les images des services cochés d'une application, sauf ceux qu'elle ignore : init ne demande rien pour eux.
func (c *candidate) followedImages() appImages {
	return imagesOf(c.st, func(name string) bool {
		return slices.ContainsFunc(c.subs, func(sr *subRow) bool {
			return sr.follow && effective(c, sr) != "manual" && slices.Contains(sr.names, name)
		})
	})
}

func (s *setup) connector(step progress) *connector {
	return &connector{env: s.env, p: s.p, run: s.run, pal: s.pal, pr: s.pr, log: s.log, step: step, back: s.back}
}

// privateHosts : les registres dont dockbump ne peut pas lire des images, pour toutes les applications détectées.
func (s *setup) privateHosts() []string {
	var apps []appImages
	for _, c := range s.cands {
		apps = append(apps, imagesOf(c.st, func(string) bool { return true }))
	}
	var out []string
	for _, n := range needsOf(s.readable, apps) {
		out = append(out, n.host)
	}
	return out
}

// findLogins, avant la première question : les images que dockbump ne peut pas lire, notées à côté de chaque application.
func (s *setup) findLogins(cands []*candidate) {
	var apps []appImages
	for _, c := range cands {
		apps = append(apps, c.followedImages())
	}
	s.readable, _ = readableNow(s.env, s.p, s.run, allImages(apps, ""))
	for i, c := range cands {
		c.logins = needsOf(s.readable, apps[i:i+1])
	}
}

// askLogin : la connexion à un registre, si les applications choisies en ont besoin. Elle n'est enregistrée qu'à l'installation. Sans compte
// connu sur le serveur, « Plus tard » est la réponse d'avance : Entrée ne bloque jamais.
func (s *setup) askLogin(host string, apps func() []appImages) question {
	missing := func() *loginNeed {
		for _, n := range needsOf(s.readable, apps()) {
			if n.host == host {
				return n
			}
		}
		return nil
	}
	return question{wanted: func() bool { return missing() != nil }, reset: func() {
		s.logins = slices.DeleteFunc(s.logins, func(l login) bool { return l.host == host })
		s.unread = slices.DeleteFunc(s.unread, func(n *loginNeed) bool { return n.host == host })
	}, put: func() error {
		need, c := missing(), s.connector(s.step())
		before, answered := s.known[host]
		c.kept, c.later = before, before == nil && (answered || len(c.saved(host)) == 0)
		start := s.env.shown
		l, err := c.ask(need, allImages(apps(), host), reply{label: "Plus tard"})
		if err != nil {
			return err
		}
		if l == nil && s.pal.tty { // la réponse, avec le nom du registre
			s.env.rewind(start)
			for _, line := range s.pal.answered("Connexion", host+", à configurer plus tard") {
				s.log(line)
			}
		}
		if s.known == nil {
			s.known = map[string]*login{}
		}
		if s.known[host] = l; l == nil {
			s.unread = append(s.unread, need)
		} else {
			s.logins = append(s.logins, *l)
		}
		return nil
	}}
}

// followedApps : les applications choisies, avec les images de leurs services cochés.
func followedApps(cands []*candidate) []appImages {
	var out []appImages
	for _, c := range cands {
		if c.following() {
			out = append(out, c.followedImages())
		}
	}
	return out
}

// missingLogins, quand init est relancé : les connexions qui manquent encore aux applications suivies.
func (s *setup) missingLogins(ch *config.Choices) ([]appImages, []*loginNeed) {
	only := map[string]bool{}
	for _, c := range ch.Stacks {
		only[c.Name] = true
	}
	if len(only) == 0 {
		return nil, nil
	}
	detected, err := s.env.Detect(s.run, only)
	if err != nil {
		return nil, nil // Docker ne répond pas : `check` le dira
	}
	apps := followedImages(ch, detected, false)
	s.readable, _ = readableNow(s.env, s.p, s.run, allImages(apps, ""))
	return apps, needsOf(s.readable, apps)
}
