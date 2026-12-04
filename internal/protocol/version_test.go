package protocol

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// capabilityVersions returns every integer constant declared in version.go
// whose name ends in "Version".
//
// The constants are read from the source rather than listed here on purpose. A
// hand-written list would need the same edit that is easy to forget, so this
// catches a new capability version the moment it is added.
func capabilityVersions(t *testing.T) map[string]int64 {
	t.Helper()
	path := "version.go"
	if _, err := os.Stat(path); err != nil {
		// go test runs in the package directory; fall back to the compiled path
		// for a binary invoked from somewhere else.
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatalf("cannot locate version.go: %v", err)
		}
		path = filepath.Join(filepath.Dir(file), "version.go")
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	found := map[string]int64{}
	for _, decl := range parsed.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range value.Names {
				if !strings.HasSuffix(name.Name, "Version") || i >= len(value.Values) {
					continue
				}
				literal, ok := value.Values[i].(*ast.BasicLit)
				if !ok || literal.Kind != token.INT {
					continue
				}
				number, err := strconv.ParseInt(literal.Value, 0, 64)
				if err != nil {
					t.Fatalf("%s: %v", name.Name, err)
				}
				found[name.Name] = number
			}
		}
	}
	if len(found) == 0 {
		t.Fatal("version.go declares no capability versions")
	}
	return found
}

// TestCapabilityVersionsAreAdvertised enforces the rule that keeps the panel's
// feature gates honest. An agent advertises CurrentVersion in every report, and
// the panel opens a capability with `report.ProtocolVersion >= pb.SomeVersion`.
// A constant left above CurrentVersion would make the panel offer a feature
// that every agent then silently refuses, which fails at runtime rather than at
// build time. CurrentVersion must therefore be the newest number in the file.
func TestCapabilityVersionsAreAdvertised(t *testing.T) {
	versions := capabilityVersions(t)
	current, ok := versions["CurrentVersion"]
	if !ok {
		t.Fatal("version.go no longer declares CurrentVersion")
	}
	newest, newestName := int64(0), ""
	for name, value := range versions {
		if value > current {
			t.Errorf("%s = %d is newer than CurrentVersion = %d; raise CurrentVersion when adding a capability", name, value, current)
		}
		if value > newest {
			newest, newestName = value, name
		}
	}
	if newest != current {
		t.Errorf("CurrentVersion = %d but %s = %d is the newest capability; CurrentVersion must name the latest", current, newestName, newest)
	}
}

// TestCurrentVersionIsAdvertised pins the value an agent sends as
// AgentMessage.protocol_version: the panel treats anything below a capability
// version as "does not support it", so zero would disable every feature.
func TestCurrentVersionIsAdvertised(t *testing.T) {
	if CurrentVersion < 1 {
		t.Fatalf("CurrentVersion = %d must be positive", CurrentVersion)
	}
}
