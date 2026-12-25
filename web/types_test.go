package web

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// The page reads what agents report by these names, and nothing else would notice one that changed on one side only.
func TestTypesMatch(t *testing.T) {
	b, err := os.ReadFile("src/lib/types.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{wire.System{}, wire.Disk{}, wire.Links{}, wire.Link{}, wire.Route{}, wire.Device{}, wire.Machine{}, wire.UPS{}} {
		of := reflect.TypeOf(v)
		m := regexp.MustCompile(`(?s)export interface ` + of.Name() + ` \{(.*?)\}\n`).FindSubmatch(b)
		if m == nil {
			t.Errorf("types.ts has no %s", of.Name())
			continue
		}
		there := map[string]bool{}
		for _, f := range regexp.MustCompile(`(\w+)\??:`).FindAllSubmatch(m[1], -1) {
			there[string(f[1])] = true
		}
		for i := range of.NumField() {
			name, _, _ := strings.Cut(of.Field(i).Tag.Get("json"), ",")
			if !there[name] {
				t.Errorf("%s.%s is not in types.ts", of.Name(), name)
			}
			delete(there, name)
		}
		for name := range there {
			t.Errorf("%s.%s is only in types.ts", of.Name(), name)
		}
	}
}
