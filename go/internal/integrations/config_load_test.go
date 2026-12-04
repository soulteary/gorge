package integrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadIntegrationConfigAppliesDefaultsAndChecksDependencies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := Load(path); !os.IsNotExist(err) {
		t.Fatalf("missing config returned %v", err)
	}
	for _, tc := range []struct{ name, config, want string }{
		{"default settings", `{"token":"fixture","dsn":"mysql"}`, ""},
		{"malformed JSON", "{", "invalid integrations configuration"},
		{"worker limit", `{"token":"fixture","dsn":"mysql","relayWorkers":17}`, "relayWorkers must be between"},
		{"retention limit", `{"token":"fixture","dsn":"mysql","inboxRetentionDays":3651}`, "invalid inbox retention"},
		{"missing DSN", `{"token":"fixture"}`, "require service token and durable MySQL DSN"},
		{"inbound missing Conduit", `{"token":"fixture","dsn":"mysql","inbound":["raw"]}`, "require authenticated Conduit"},
		{"unsupported Conduit scheme", `{"token":"fixture","dsn":"mysql","conduitURI":"ftp://conduit.example.test"}`, "invalid Conduit endpoint"},
		{"unsupported inbound provider", `{"token":"fixture","dsn":"mysql","conduitURI":"https://conduit.example.test","conduitToken":"fixture","inbound":["unknown"]}`, "unsupported inbound provider"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if tc.want == "" {
				if err != nil || cfg.Listen != ":8210" || cfg.RelayWorkers != 4 || cfg.InboxRetentionDays != 30 {
					t.Fatalf("load config: %+v, %v", cfg, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("load returned %v, want %q", err, tc.want)
			}
		})
	}
}

func TestIntegrationConfigRejectsInvalidProviderSettings(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		target    Target
		want      string
	}{
		{"empty target name", "", Target{Type: "github"}, "invalid target key"},
		{"unsupported target", "custom", Target{Type: "custom"}, "unsupported integration target"},
		{"incomplete SMS", "sms", Target{Type: "twilio"}, "incomplete Twilio credentials"},
		{"wrong SMS endpoint", "sms", Target{Type: "twilio", URL: "https://api.twilio.com", User: "fixture", Secret: "fixture", From: "+15550123456"}, "twilio base URL must be canonical"},
		{"incomplete SNS", "sms", Target{Type: "sns"}, "incomplete SNS credentials"},
		{"wrong SNS region", "sms", Target{Type: "sns", URL: "https://sns.us-west-2.amazonaws.com", User: "fixture", Secret: "fixture", Region: "us-east-1"}, "SNS endpoint must match region"},
		{"missing Jira credentials", "issues", Target{Type: "jira", URL: "https://jira.example.test"}, "incomplete JIRA OAuth1 credentials"},
		{"unreadable Jira key", "issues", Target{Type: "jira", URL: "https://jira.example.test", ConsumerKey: "fixture", PrivateKey: "invalid encoding"}, "invalid JIRA RSA signing key"},
		{"GitHub requires TLS", "issues", Target{Type: "github", URL: "http://api.github.com"}, "target requires fixed HTTPS base URL"},
		{"GitHub unexpected path", "issues", Target{Type: "github", URL: "https://api.github.com/api"}, "GitHub base URL must be canonical"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Token: "fixture", DSN: "mysql", Targets: map[string]Target{tc.key: tc.target}}
			if err := cfg.Validate(); err == nil || err.Error() != tc.want {
				t.Fatalf("Validate() = %v, want %q", err, tc.want)
			}
		})
	}
}
