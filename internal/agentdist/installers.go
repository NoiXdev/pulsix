package agentdist

import (
	"embed"
	"io/fs"
)

//go:embed all:installers
var embeddedInstallers embed.FS

// MacPackage is the signed macOS package's name (backlog 3.137c): the
// release asset, the file the image embeds and the download's name.
const MacPackage = "pulsix-agent-darwin-universal.pkg"

// Installers returns the embedded installer directory, or nil when this
// build carries no installer (a local or CI build, or a release whose
// package was not signed): the rollout page then offers none.
func Installers() fs.FS { return installersFS(embeddedInstallers) }

// installersFS is Installers over any filesystem.
func installersFS(fsys fs.FS) fs.FS {
	sub, err := fs.Sub(fsys, "installers")
	if err != nil {
		panic(err)
	}
	if _, err := fs.Stat(sub, MacPackage); err != nil {
		return nil
	}
	return sub
}
