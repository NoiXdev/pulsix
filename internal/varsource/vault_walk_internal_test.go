package varsource

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
)

// faultFS is a MapFS that fails chosen calls: Stat of a name, ReadDir of
// a directory, Open of a file, or the Info of a directory entry.
type faultFS struct {
	fstest.MapFS
	statErr, readDirErr, openErr, infoErr map[string]error
}

func (f faultFS) Stat(name string) (fs.FileInfo, error) {
	if err := f.statErr[name]; err != nil {
		return nil, err
	}
	return f.MapFS.Stat(name)
}

func (f faultFS) Open(name string) (fs.File, error) {
	if err := f.openErr[name]; err != nil {
		return nil, err
	}
	return f.MapFS.Open(name)
}

func (f faultFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := f.readDirErr[name]; err != nil {
		return nil, err
	}
	entries, err := f.MapFS.ReadDir(name)
	for i, e := range entries {
		if err := f.infoErr[path.Join(name, e.Name())]; err != nil {
			entries[i] = badInfoEntry{e, err}
		}
	}
	return entries, err
}

type badInfoEntry struct {
	fs.DirEntry
	err error
}

func (e badInfoEntry) Info() (fs.FileInfo, error) { return nil, e.err }

var errDenied = errors.New("permission denied")

// TestVaultWalkListsWhatItCannotRead: a tree, a directory or a file the
// walk cannot read may hold variables, so it is listed unread; a file
// that went away meanwhile is not.
func TestVaultWalkListsWhatItCannotRead(t *testing.T) {
	files := fstest.MapFS{
		"group_vars/all.yml":     {Data: []byte("a: 1\n")},
		"group_vars/web.yml":     {Data: []byte("b: 1\n")},
		"host_vars/h1/main.yml":  {Data: []byte("c: 1\n")},
		"inventories/x/vars.yml": {Data: []byte("d: 1\n")},
	}
	tests := []struct {
		name       string
		fsys       faultFS
		wantUnread []string
	}{
		{"the tree", faultFS{MapFS: files, statErr: map[string]error{".": errDenied}}, []string{"pre/."}},
		{"a directory", faultFS{MapFS: files, readDirErr: map[string]error{"group_vars": errDenied}}, []string{"pre/group_vars"}},
		{"a directory's entry", faultFS{MapFS: files, infoErr: map[string]error{"host_vars/h1": errDenied}}, []string{"pre/host_vars/h1"}},
		{"a file", faultFS{MapFS: files, openErr: map[string]error{"group_vars/web.yml": errDenied}}, []string{"pre/group_vars/web.yml"}},
		{"a file gone meanwhile", faultFS{MapFS: files, openErr: map[string]error{"group_vars/web.yml": fs.ErrNotExist}}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := newVaultSet(context.Background())
			v.walk(tc.fsys, "pre/", isVarsFile, nil)
			if !slices.Equal(v.unread, tc.wantUnread) {
				t.Fatalf("unread = %q; want %q", v.unread, tc.wantUnread)
			}
		})
	}
}

// TestVaultWalkLimits: the walk stops at its entry, file and byte limits,
// reads a file once whatever names lead to it, and stops reading once the
// time is up.
func TestVaultWalkLimits(t *testing.T) {
	files := fstest.MapFS{"group_vars/all.yml": {Data: []byte("secret: !vault |\n  $ANSIBLE_VAULT;1.1;AES256\n  6162\n")}}
	read := func(prep func(v *vaultSet)) *vaultSet {
		v := newVaultSet(context.Background())
		prep(v)
		v.walk(files, "", isVarsFile, nil)
		return v
	}
	if v := read(func(v *vaultSet) { v.entries = maxVaultEntries }); !v.stop || len(v.names) != 0 {
		t.Fatalf("past the entry limit: stop %v, names %v", v.stop, v.names)
	}
	if v := read(func(v *vaultSet) { v.files = maxVaultFilesRead }); !v.stop || len(v.names) != 0 {
		t.Fatalf("past the file limit: stop %v, names %v", v.stop, v.names)
	}
	if v := read(func(v *vaultSet) { v.bytes = maxVaultBytes }); !v.stop || len(v.names) != 0 {
		t.Fatalf("past the byte limit: stop %v, names %v", v.stop, v.names)
	}

	v := newVaultSet(context.Background())
	v.readVarsFile(files, "group_vars/all.yml", "group_vars/all.yml")
	v.readVarsFile(files, "group_vars/all.yml", "group_vars/all.yml")
	if v.files != 1 || len(v.names) != 1 {
		t.Fatalf("a file read twice: %d reads, names %v", v.files, v.names)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v = newVaultSet(ctx)
	v.readVarsFile(files, "group_vars/all.yml", "group_vars/all.yml")
	if !v.stop || v.files != 0 {
		t.Fatalf("after the time limit: stop %v, %d reads", v.stop, v.files)
	}
}

// TestVaultLinksTheWalkLeavesOut: a link to a hidden directory is not
// followed, and past maxVaultLinks links along one path the read goes on
// without the rest, Cut.
func TestVaultLinksTheWalkLeavesOut(t *testing.T) {
	root := t.TempDir()
	writeDir(t, root, map[string]string{"real/vars/main.yml": "x: " + vaultTag})
	symlink(t, filepath.Join(root, "real"), filepath.Join(root, ".hidden"))
	symlink(t, filepath.Join(root, "real"), filepath.Join(root, "linked"))
	fsys := os.DirFS(root)
	tree := vaultTree{fsys: fsys, match: isVarsFile}

	v := newVaultSet(context.Background())
	v.followLink(tree, ".hidden", nil, 0)
	if v.files != 0 || v.incomplete {
		t.Fatalf("a hidden link was followed: %d reads, incomplete %v", v.files, v.incomplete)
	}
	v.followLink(tree, "linked", nil, maxVaultLinks)
	if v.files != 0 || !v.incomplete {
		t.Fatalf("past the link limit: %d reads, incomplete %v; want none read and the read Cut", v.files, v.incomplete)
	}
	v.followLink(tree, "linked", nil, maxVaultLinks-1)
	if v.files != 1 {
		t.Fatalf("within the link limit: %d reads; want the linked file read", v.files)
	}
}
