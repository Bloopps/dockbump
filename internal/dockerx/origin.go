package dockerx

import (
	"encoding/json"
	"strings"
	"time"
)

// Origin dit d'où vient une image du serveur. built : elle y a été construite, sans jamais avoir été téléchargée (Docker 29 et plus le
// sait ; avant, toujours faux). missing : elle n'est pas, ou plus, sur le serveur.
func Origin(run Runner, image string) (built, missing bool) {
	r := run.Run([]string{"docker", "image", "inspect", "--format", "{{json .Identity}}", image}, false, 30*time.Second)
	if r.RC != 0 {
		return false, strings.Contains(strings.ToLower(r.Err), "no such image")
	}
	var id struct{ Build, Pull []json.RawMessage }
	return json.Unmarshal([]byte(r.Out), &id) == nil && len(id.Build) > 0 && len(id.Pull) == 0, false
}
