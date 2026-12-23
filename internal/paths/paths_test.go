package paths

import "testing"

func TestDetect(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	p := Detect(get, "")
	if p.Config != "/etc/dockbump/config.toml" || p.State != "/var/lib/dockbump/state.json" ||
		p.Lock != "/var/lib/dockbump/lock" || p.Webhook != "/etc/dockbump/webhook" || p.OldWebhook != "/etc/dockbump/discord_webhook" || p.DockerConfig != "/var/lib/dockbump/docker" {
		t.Errorf("défauts : %+v", p)
	}
	env = map[string]string{"CONFIGURATION_DIRECTORY": "/etc/du:/etc/autre", "STATE_DIRECTORY": "/var/lib/du/",
		"DOCKER_CONFIG": "/srv/docker"}
	p = Detect(get, "/tmp/essai.toml")
	if p.Config != "/tmp/essai.toml" || p.Webhook != "/etc/du/webhook" || p.State != "/var/lib/du/state.json" ||
		p.Lock != "/var/lib/du/lock" || p.DockerConfig != "/srv/docker" || p.GithubToken != "/etc/du/github_token" {
		t.Errorf("systemd : %+v", p)
	}
}
