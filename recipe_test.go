package profiler

import (
	"os"
	"strings"
	"testing"
)

// The recipe is how a Bogie app installs this module. These strings are the
// public API the generated wiring calls; a rename here without a matching
// manifest change would leave `bogie r add profiler` writing code that does
// not compile.
func TestRecipeManifestWiresPublicAPI(t *testing.T) {
	manifest, err := os.ReadFile("bogie-recipe.yaml")
	if err != nil {
		t.Fatal(err)
	}
	glue, err := os.ReadFile("recipe/profiler.go.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	body := string(manifest) + "\n" + string(glue)
	for _, want := range []string{
		"schema: 1",
		"name: profiler",
		`bogie: ">=1.3.0"`,
		"github.com/bogie-go/profiler@v0.1.0",
		"recipe/profiler.go.tmpl",
		"app/controllers/profiler.go",
		"profiler.EnabledFromEnv",
		"profiler.New(profiler.Config{})",
		"prof.ObserveQuery",
		"prof.SetLogger(log)",
		"server.UseProfiler(prof)",
		"s.profiler.Middleware()",
		"s.profiler.RegisterRoutes(r)",
		"func (s *Server) UseProfiler(p *profiler.Profiler)",
		"BOGIE_PROFILER=false",
		"BOGIE_PROFILER=true",
		"http://localhost:3000/__profiler",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("recipe is missing %q", want)
		}
	}
}
