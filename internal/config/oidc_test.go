package config

import "testing"

func TestSharedDefaultLogin(t *testing.T) {
	for _, tc := range []struct {
		extra, want string
		invalid     bool
	}{
		{``, "cas", false}, {`,"default_login":""`, "", false}, {`,"default_login":"oidc"`, "oidc", false}, {`,"default_login":"cas"`, "cas", false}, {`,"default_login":"both"`, "", true},
	} {
		raw := `{"cas":{"enabled":true,"public_url":"https://console.example","base_url":"https://cas.example"},"oidc":{"enabled":true,"issuer":"https://identity.example","client_id":"id","public_url":"https://console.example"}` + tc.extra + `}`
		c, e := Load(writeConfig(t, "appsettings.json", raw))
		if (e != nil) != tc.invalid || (!tc.invalid && c.DefaultLogin != tc.want) {
			t.Fatalf("default %s: got %s err %v", tc.extra, c.DefaultLogin, e)
		}
	}
	if _, e := Load(writeConfig(t, "appsettings.json", `{"default_login":"oidc"}`)); e == nil {
		t.Fatal("accepted disabled default provider")
	}
}
