package profiler

import "testing"

func TestEnabled(t *testing.T) {
	for _, c := range []struct {
		env, credentials, flag string
		want                   bool
	}{
		{"development", "", "", true},
		{"", "", "", true},
		{"development", "development", "true", true},
		{"development", "", "false", false},
		{"development", "", "0", true},
		{"production", "staging", "", false},
		{"production", "staging", "false", false},
		{"production", "staging", "true", true},
		{"production", "", "true", false},
		{"production", "production", "true", false},
		{"production", "development", "true", false},
		{"test", "", "true", false},
		{"test", "", "", false},
		{"staging", "", "true", false},
	} {
		if got := Enabled(c.env, c.credentials, c.flag); got != c.want {
			t.Errorf("Enabled(%q, %q, %q) = %v, want %v", c.env, c.credentials, c.flag, got, c.want)
		}
	}
}

func TestEnabledFromEnv(t *testing.T) {
	t.Setenv(FlagVar, "false")
	if EnabledFromEnv("development", "") {
		t.Error("BOGIE_PROFILER=false should turn development off")
	}
	t.Setenv(FlagVar, "true")
	if !EnabledFromEnv("production", "staging") {
		t.Error("BOGIE_PROFILER=true should turn staging on")
	}
	if EnabledFromEnv("production", "") {
		t.Error("production must stay off")
	}
	t.Setenv(FlagVar, "")
	if !EnabledFromEnv("", "") {
		t.Error("an unset environment is development")
	}
}
