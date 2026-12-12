package profiler

import "os"

// FlagVar is the environment variable that switches the profiler: "false"
// turns it off in development, "true" turns it on in staging. Production
// and test ignore it.
const FlagVar = "BOGIE_PROFILER"

// Enabled is the rule for whether a process should build a Profiler. env is
// the app's environment ("development", "test" or "production") and
// credentials the credentials it reads, which for a Bogie app is the
// environment unless set otherwise; staging is production behaviour reading
// the staging credentials. flag is the value of FlagVar.
//
//   - development: on unless flag is "false"
//   - staging (env "production", credentials "staging"): on only if flag is "true"
//   - production, test, anything else: off
//
// An empty env means development and an empty credentials means env, as in
// a Bogie app's config.
func Enabled(env, credentials, flag string) bool {
	if env == "" {
		env = "development"
	}
	if credentials == "" {
		credentials = env
	}
	switch {
	case env == "development":
		return flag != "false"
	case env == "production" && credentials == "staging":
		return flag == "true"
	default:
		return false
	}
}

// EnabledFromEnv is Enabled with flag read from FlagVar. Pass the values of
// the app's own environment variables, e.g. os.Getenv(config.EnvVar) and
// os.Getenv(config.CredentialsVar) in a Bogie app.
func EnabledFromEnv(env, credentials string) bool {
	return Enabled(env, credentials, os.Getenv(FlagVar))
}
