// Package rulepacks embeds the rule packs, one YAML file per version of a
// policy wording, and parses them into a registry. It sits outside
// internal/rules because the engine does no I/O and can't import io/fs
// (ADR 0005); the engine's parser takes the bytes this package hands it.
//
// A published pack never changes. A change to one means a new version in a
// new file.
package rulepacks

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

//go:embed */*.yaml
var files embed.FS

// listsSuffix ends the name of a transcription file ("godigit-2024-lists.yaml"),
// which sits beside its rule pack but isn't one (ADR 0018).
const listsSuffix = "-lists.yaml"

// documentsSuffix ends the name of the claim-document list's transcription
// ("godigit-2024-documents.yaml"), also beside its pack and not one. It is
// embedded and read by no code until the reviewer has checked it and its
// SHA-256 is pinned (week 7, session 2).
const documentsSuffix = "-documents.yaml"

// Paths lists the embedded pack files, such as
// "arogya-sanjeevani/godigit-2024.yaml", in lexical order. The transcription
// files beside them are listed by ListsPaths (the claim-document list is
// left out of both until it is published).
func Paths() ([]string, error) {
	all, err := fs.Glob(files, "*/*.yaml")
	if err != nil {
		return nil, err
	}
	packs := make([]string, 0, len(all))
	for _, p := range all {
		if !strings.HasSuffix(p, listsSuffix) && !strings.HasSuffix(p, documentsSuffix) {
			packs = append(packs, p)
		}
	}
	return packs, nil
}

// ListsPaths lists the embedded transcription files, such as
// "arogya-sanjeevani/godigit-2024-lists.yaml", in lexical order.
func ListsPaths() ([]string, error) {
	return fs.Glob(files, "*/*"+listsSuffix)
}

// Source returns the bytes of one embedded pack or transcription file.
func Source(path string) ([]byte, error) {
	return files.ReadFile(path)
}

var registry = sync.OnceValues(func() (*rules.Registry, error) {
	paths, err := Paths()
	if err != nil {
		return nil, err
	}
	packs := make([]*rules.Pack, 0, len(paths))
	for _, path := range paths {
		src, err := Source(path)
		if err != nil {
			return nil, err
		}
		p, err := rules.ParsePack(src)
		if err != nil {
			return nil, fmt.Errorf("rulepacks: %s: %w", path, err)
		}
		packs = append(packs, p)
	}
	return rules.NewRegistry(packs...)
})

// Registry parses every embedded pack, once, and returns them as a registry.
func Registry() (*rules.Registry, error) {
	return registry()
}
