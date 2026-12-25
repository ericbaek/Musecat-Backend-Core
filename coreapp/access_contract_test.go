package coreapp

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v2"

	"github.com/ericbaek/musecat-backend-core/service/access"
)

// A wire projection is allowed. Direct record reads or writes in handlers,
// hooks and workers would create a second permission source.
func TestRuntimeHasNoLegacyUserRoleStorage(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Dir(filepath.Dir(source))
	legacySQL := regexp.MustCompile("(?i)\\b(?:user|u)\\.(?:tags|owns)\\b")
	unquote := strings.NewReplacer("`", "", `"`, "", "[", "", "]", "")
	skipped := []string{"node_modules", "vendor", "testdata", "tests", "testutil"}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Cover root entrypoints, native auth and future runtime packages too.
			if path != root && (strings.HasPrefix(d.Name(), ".") || slices.Contains(skipped, d.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					break
				}
				value, _ := strconv.Unquote(n.Value)
				if legacySQL.MatchString(unquote.Replace(value)) {
					t.Errorf("%s: legacy role query", fset.Position(n.Pos()))
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || len(n.Args) == 0 || (!strings.HasPrefix(sel.Sel.Name, "Get") && !strings.HasPrefix(sel.Sel.Name, "Set")) {
					break
				}
				field, ok := n.Args[0].(*ast.BasicLit)
				if !ok || field.Kind != token.STRING {
					break
				}
				name, _ := strconv.Unquote(field.Value)
				if name == "tags" || name == "owns" {
					t.Errorf("%s: use service/access for current grants", fset.Position(n.Pos()))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOpenAPICapabilityNamesMatchPrivateResponse(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	spec, err := os.ReadFile(filepath.Join(filepath.Dir(source), "../docs/openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any
				Required   []string
			}
		}
	}
	if err := yaml.Unmarshal(spec, &contract); err != nil {
		t.Fatal(err)
	}
	schema := contract.Components.Schemas["AccountCapabilities"]
	if _, ok := contract.Components.Schemas["UserProfile"].Properties["capabilities"]; !ok {
		t.Fatal("missing UserProfile.capabilities")
	}
	until := time.Now()
	for _, expiry := range []*time.Time{nil, &until} {
		raw, err := json.Marshal(access.Capabilities{SupporterUntil: expiry})
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]any
		if err = json.Unmarshal(raw, &keys); err != nil {
			t.Fatal(err)
		}
		for key := range keys {
			if _, ok := schema.Properties[key]; !ok {
				t.Errorf("missing capability %s in OpenAPI", key)
			}
		}
		for _, key := range schema.Required {
			if _, ok := keys[key]; !ok {
				t.Errorf("missing required capability %s", key)
			}
		}
		if expiry != nil && len(keys) != len(schema.Properties) {
			t.Error("unused capability in OpenAPI")
		}
	}
}

func TestOpenAPIGameDeltaUndoIsOptionalAndAddOnly(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	spec, err := os.ReadFile(filepath.Join(filepath.Dir(source), "../docs/openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	type schema struct {
		Required   []string
		Properties map[string]struct {
			Type                 string
			AdditionalProperties struct{ Enum []string } `yaml:"additionalProperties"`
		}
	}
	var contract struct {
		Components struct {
			Schemas struct {
				Add    schema `yaml:"GameAtomInput"`
				Modify schema `yaml:"GameAtomModifyInput"`
				Delta  schema `yaml:"UpdateArcadeGameRequest"`
			}
		}
	}
	if err := yaml.Unmarshal(spec, &contract); err != nil {
		t.Fatal(err)
	}
	schemas := contract.Components.Schemas
	add, modify, delta := schemas.Add, schemas.Modify, schemas.Delta
	if add.Properties["restore_id"].Type != "string" || slices.Contains(add.Required, "restore_id") {
		t.Error("add must accept an optional restore_id")
	}
	if _, ok := modify.Properties["restore_id"]; ok || len(modify.Properties) == 0 {
		t.Error("restore_id is not part of a modify object")
	}
	reasons := delta.Properties["remove_reasons"]
	if reasons.Type != "object" || slices.Contains(delta.Required, "remove_reasons") ||
		!slices.Equal(reasons.AdditionalProperties.Enum, []string{"gone", "wrong", "other"}) {
		t.Error("remove_reasons must allow only the three optional removal annotations")
	}
}
