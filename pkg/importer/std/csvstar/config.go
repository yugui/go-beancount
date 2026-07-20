package csvstar

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yugui/go-beancount/pkg/importer"
)

// config is the on-disk shape of a csvstar instance: the Starlark program,
// given inline or via a file path. Exactly one of the two fields must be
// set.
type config struct {
	Program     string `toml:"program"`
	ProgramFile string `toml:"program_file"`
}

// newImporter is the factory registered under kind "csv-star". It decodes
// the program (inline or from program_file), compiles it into a
// [*csvbase.Driver] bound to name, and returns an error when the config is
// malformed or the program fails to compile.
func newImporter(name string, decode func(dest any) error) (importer.Importer, error) {
	if decode == nil {
		return nil, fmt.Errorf("csvstar: configure: nil decoder")
	}
	var cfg config
	if err := decode(&cfg); err != nil {
		return nil, fmt.Errorf("csvstar: configure: %w", err)
	}

	prog := strings.TrimSpace(cfg.Program)
	progFile := strings.TrimSpace(cfg.ProgramFile)
	switch {
	case prog != "" && progFile != "":
		return nil, fmt.Errorf("csvstar: configure: program and program_file are mutually exclusive")
	case prog == "" && progFile == "":
		return nil, fmt.Errorf("csvstar: configure: one of program or program_file is required")
	}

	var src, displayName, baseDir string
	if progFile != "" {
		data, err := os.ReadFile(progFile)
		if err != nil {
			return nil, fmt.Errorf("csvstar: configure: read program: %w", err)
		}
		src = string(data)
		displayName = progFile
		baseDir = filepath.Dir(progFile)
	} else {
		src = cfg.Program
		displayName = name + ".program"
		baseDir = "."
	}

	drv, err := compileProgram(name, src, displayName, baseDir)
	if err != nil {
		return nil, fmt.Errorf("csvstar: configure: %w", err)
	}
	return drv, nil
}
