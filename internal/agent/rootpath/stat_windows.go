package rootpath

import "errors"

// errWindows: owner bits do not describe Windows rights, so nothing is
// checked there; ForProcess never returns a guard on Windows.
var errWindows = errors.New("root-only paths are not checked on Windows")

type osFS struct{}

func (osFS) lstat(string) (entry, error)      { return entry{}, errWindows }
func (osFS) readlink(string) (string, error)  { return "", errWindows }
func (osFS) userMounted(string) (bool, error) { return false, errWindows }
