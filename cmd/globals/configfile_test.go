package globals

import "testing"

func TestResolveConfigFile(t *testing.T) {
	tests := []struct {
		name       string
		configFile string
		profile    string
		want       string
	}{
		{"explicit selection wins over profile", "custom.yaml", "ue57", "custom.yaml"},
		{"named profile", "", "ue57", "ludus-ue57.yaml"},
		{"default", "", "", "ludus.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origConfig, origProfile := ConfigFile, Profile
			t.Cleanup(func() { ConfigFile, Profile = origConfig, origProfile })

			ConfigFile = tt.configFile
			Profile = tt.profile

			if got := ResolveConfigFile(); got != tt.want {
				t.Errorf("ResolveConfigFile() = %q, want %q", got, tt.want)
			}
		})
	}
}
