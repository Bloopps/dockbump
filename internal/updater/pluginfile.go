package updater

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Bloopps/dockbump/internal/traefik"
)

// pluginBackups : nombre de copies de la configuration statique gardées par service Traefik.
const pluginBackups = 10

// pluginEdit décrit une modification de la configuration statique de Traefik, avec de quoi la remettre.
type pluginEdit struct {
	Path     string      // fichier modifié
	Backup   string      // copie d'avant (dossier d'état, 0600)
	Hash     string      // empreinte sha256 de la copie
	Mode     os.FileMode // droits du fichier d'avant
	UID, GID int         // propriétaire du fichier d'avant
}

var backupNameRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// pluginBackupDir : copies des configurations statiques, à côté du fichier d'état.
func (u *Updater) pluginBackupDir() string {
	return filepath.Join(filepath.Dir(u.cfg.Settings.StateFile), "plugins")
}

// readStatic lit le fichier de configuration statique à modifier. Un lien symbolique ou un fichier à plusieurs liens
// est refusé : le renommage de l'écriture atomique le remplacerait par un autre fichier sans que Traefik le voie.
func readStatic(path string) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("configuration Traefik illisible : %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%s est un lien symbolique : à modifier à la main", path)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s n'est pas un fichier", path)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return nil, nil, fmt.Errorf("%s a plusieurs liens (%d) : à modifier à la main", path, st.Nlink)
	}
	if info.Size() > traefik.MaxConfigSize {
		return nil, nil, fmt.Errorf("%s trop grand (%d octets)", path, info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("configuration Traefik illisible : %w", err)
	}
	return data, info, nil
}

// setPluginVersion copie la configuration statique de Traefik dans le dossier d'état, puis y écrit la version du
// plugin (seule cette valeur change, écriture atomique, mêmes droits et même propriétaire). Le fichier écrit est relu :
// en cas d'écart, la copie est remise et une erreur est renvoyée. Traefik n'est pas redémarré ici.
func (u *Updater) setPluginVersion(service, path, name, version string) (*pluginEdit, error) {
	data, info, err := readStatic(path)
	if err != nil {
		return nil, err
	}
	before, err := traefik.Parse(data, path)
	if err != nil {
		return nil, fmt.Errorf("configuration Traefik illisible : %w", err)
	}
	out, err := traefik.SetVersion(data, path, name, version)
	if err != nil {
		return nil, err
	}
	if n := changedLines(data, out); n != 1 {
		return nil, fmt.Errorf("modification refusée : %d lignes changées (une attendue)", n)
	}
	edit, err := u.backupStatic(service, path, data, info)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(path, out, edit.Mode, edit.UID, edit.GID, data); err != nil {
		return nil, fmt.Errorf("écriture de %s : %w", path, err)
	}
	if err := checkWritten(path, before, name, version); err != nil {
		if rerr := u.restoreStatic(edit); rerr != nil {
			return nil, fmt.Errorf("%w ; remise de la copie impossible : %w (copie : %s)", err, rerr, edit.Backup)
		}
		return nil, fmt.Errorf("%w (copie remise)", err)
	}
	return edit, nil
}

// checkWritten relit le fichier écrit sur le disque : mêmes plugins qu'avant, sauf la version de name.
func checkWritten(path string, before []traefik.Plugin, name, version string) error {
	after, err := traefik.ReadPlugins(path)
	if err != nil {
		return fmt.Errorf("fichier écrit illisible : %w", err)
	}
	if err := traefik.SameExceptVersion(before, after, name, version); err != nil {
		return fmt.Errorf("fichier écrit : %w", err)
	}
	return nil
}

// restoreStatic remet la copie d'avant (atomique, droits et propriétaire d'avant) après avoir vérifié son empreinte.
func (u *Updater) restoreStatic(e *pluginEdit) error {
	data, err := os.ReadFile(e.Backup)
	if err != nil {
		return fmt.Errorf("copie illisible : %w", err)
	}
	if h := hashOf(data); h != e.Hash {
		return fmt.Errorf("copie %s modifiée (empreinte %s, attendue %s)", e.Backup, h[:12], e.Hash[:min(12, len(e.Hash))])
	}
	if err := writeAtomic(e.Path, data, e.Mode, e.UID, e.GID, nil); err != nil {
		return fmt.Errorf("remise de %s : %w", e.Path, err)
	}
	got, err := os.ReadFile(e.Path)
	if err != nil || !bytes.Equal(got, data) {
		return fmt.Errorf("remise de %s : relecture différente de la copie", e.Path)
	}
	return nil
}

// backupStatic écrit la copie d'avant dans le dossier d'état (0600) et ne garde que les pluginBackups dernières de ce
// service. Nom : <service>-<date UTC>-<numéro>-<fichier>, qui se trie par date.
func (u *Updater) backupStatic(service, path string, data []byte, info os.FileInfo) (*pluginEdit, error) {
	dir := u.pluginBackupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("dossier des copies : %w", err)
	}
	prefix := backupNameRE.ReplaceAllString(service, "_") + "-"
	stamp := time.Unix(u.now(), 0).UTC().Format("20060102T150405Z")
	// copies de ce service seulement (« traefik-dev-… » n'est pas une copie de « traefik »)
	own := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `[0-9]{8}T[0-9]{6}Z-([0-9]{2})-`)
	existing := ownBackups(dir, own)
	n := 1
	for _, b := range existing {
		if strings.HasPrefix(b, prefix+stamp+"-") {
			k, _ := strconv.Atoi(own.FindStringSubmatch(b)[1])
			n = max(n, k+1)
		}
	}
	var name string
	var f *os.File
	for ; ; n++ {
		if n > 99 {
			return nil, fmt.Errorf("copie de %s : trop de copies à la même seconde", path)
		}
		name = filepath.Join(dir, fmt.Sprintf("%s%s-%02d-%s", prefix, stamp, n, filepath.Base(path)))
		var err error
		f, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("copie de %s : %w", path, err)
		}
	}
	_, werr := f.Write(data)
	if serr := f.Sync(); werr == nil {
		werr = serr
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(name)
		return nil, fmt.Errorf("copie de %s : %w", path, werr)
	}
	e := &pluginEdit{Path: path, Backup: name, Hash: hashOf(data), Mode: info.Mode().Perm(), UID: -1, GID: -1}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		e.UID, e.GID = int(st.Uid), int(st.Gid)
	}
	pruneBackups(dir, own, filepath.Base(name), pluginBackups)
	return e, nil
}

// ownBackups : noms des copies d'un service, triés (donc par date).
func ownBackups(dir string, own *regexp.Regexp) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && own.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// pruneBackups supprime les copies les plus anciennes d'un service au-delà de keep, jamais celle qui vient d'être
// écrite (current), même si l'horloge a reculé.
func pruneBackups(dir string, own *regexp.Regexp, current string, keep int) {
	mine := ownBackups(dir, own)
	extra := len(mine) - keep
	for _, b := range mine {
		if extra <= 0 {
			break
		}
		if b == current {
			continue
		}
		os.Remove(filepath.Join(dir, b))
		extra--
	}
}

// writeAtomic écrit data dans path : fichier temporaire dans le même dossier, droits et propriétaire donnés (uid -1 :
// inchangé), fsync, renommage, fsync du dossier. Si expect n'est pas nil, le fichier en place doit encore valoir expect
// juste avant le renommage (sinon quelqu'un l'a modifié entre-temps : rien n'est écrit).
func writeAtomic(path string, data []byte, mode os.FileMode, uid, gid int, expect []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".dockbump-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	done := false
	defer func() {
		if !done {
			os.Remove(tmp)
		}
	}()
	_, err = f.Write(data)
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode.Perm()); err != nil {
		return err
	}
	if uid >= 0 {
		if err := os.Lchown(tmp, uid, gid); err != nil {
			return err
		}
	}
	if expect != nil {
		cur, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(cur, expect) {
			return fmt.Errorf("fichier modifié pendant l'opération, rien n'est écrit")
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	done = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync() // le renommage est fait ; un échec ici ne le défait pas
		d.Close()
	}
	return nil
}

// changedLines compte les lignes qui diffèrent (même nombre de lignes attendu ; sinon -1).
func changedLines(a, b []byte) int {
	x, y := bytes.Split(a, []byte("\n")), bytes.Split(b, []byte("\n"))
	if len(x) != len(y) {
		return -1
	}
	n := 0
	for i := range x {
		if !bytes.Equal(x[i], y[i]) {
			n++
		}
	}
	return n
}

func hashOf(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
