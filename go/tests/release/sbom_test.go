package release

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const modules = "linux-amd64/workbench: go1.27.4\n" +
	"\tpath\tgithub.com/axonops/axonops-workbench/go/cmd/workbench\n" +
	"\tmod\tgithub.com/axonops/axonops-workbench/go\t(devel)\t\n" +
	"\tdep\texample.com/a\tv1.0.0\th1:AAAA=\n" +
	"\tdep\texample.com/b\tv2.1.0\th1:BBBB=\n" +
	"\t=>\texample.com/b-fork\tv2.1.1\th1:CCCC=\n" +
	"\tbuild\t-tags=production\n"

func TestGenSBOM(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	script, _ := filepath.Abs(filepath.Join("..", "..", "scripts", "gen-sbom.py"))
	dir := t.TempDir()
	in := filepath.Join(dir, "go-modules.txt")
	if err := os.WriteFile(in, []byte(modules), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	if b, err := exec.Command("python3", script, "v2.0.0", out, in).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}

	var cdx struct {
		BomFormat  string `json:"bomFormat"`
		Components []struct {
			Name, Version, Purl string
		} `json:"components"`
	}
	read(t, filepath.Join(out, "sbom.cyclonedx.json"), &cdx)
	if cdx.BomFormat != "CycloneDX" || len(cdx.Components) != 2 {
		t.Fatalf("cyclonedx: %+v", cdx)
	}
	names := cdx.Components[0].Name + " " + cdx.Components[1].Name
	if !strings.Contains(names, "example.com/a") || !strings.Contains(names, "example.com/b-fork") || strings.Contains(names, "example.com/b ") {
		t.Errorf("the replacement should be listed, not the original: %s", names)
	}

	var spdx struct {
		SPDXVersion string `json:"spdxVersion"`
		Packages    []struct{ Name string }
	}
	read(t, filepath.Join(out, "sbom.spdx.json"), &spdx)
	if spdx.SPDXVersion != "SPDX-2.3" || len(spdx.Packages) != 3 { // the product and two modules
		t.Fatalf("spdx: %+v", spdx)
	}

	if err := os.WriteFile(in, []byte("nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if exec.Command("python3", script, "v2.0.0", out, in).Run() == nil {
		t.Error("an input without dependencies was accepted")
	}
}

func read(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
