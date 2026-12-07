package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// The configuration example in the user guide must load, and every key
// in it must be one the program reads. A wrong type makes lazycvs drop
// the whole file (the example had `timeout = "60s"` and a list of
// strings for favorites; audit 2026-12-07, B6), and a key nobody reads
// promises a setting that does nothing.
func TestUserGuideExampleLoads(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "docs", "USER_GUIDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	var example string
	for _, block := range strings.Split(string(guide), "```toml\n")[1:] {
		body := strings.SplitN(block, "```", 2)[0]
		if strings.Contains(body, "[cvs]") && strings.Contains(body, "[editor]") {
			example = body
		}
	}
	if example == "" {
		t.Fatal("no toml block with [cvs] and [editor] found in docs/USER_GUIDE.md")
	}
	cfg := DefaultConfig()
	meta, err := toml.Decode(example, cfg)
	if err != nil {
		t.Fatalf("the user guide's example does not load: %v", err)
	}
	for _, key := range meta.Undecoded() {
		t.Errorf("the user guide's example sets %q, which the program does not read", key.String())
	}
}
