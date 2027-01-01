package scanner

import "github.com/war-and-code/dircue/v2/internal/profile"

// driveRoot returns the first path segment when it is a name such as "C:". A
// repository can contain that directory on Linux and macOS, but a saved map
// cannot tell a path below it from an absolute Windows path.
func driveRoot(name string) (string, bool) {
	if len(name) < 2 || name[1] != ':' || len(name) > 2 && name[2] != '/' {
		return "", false
	}
	letter := name[0] | 0x20
	return name[:2], letter >= 'a' && letter <= 'z'
}

// nonportableTree reports the directory as omitted, so that every inventory
// knows that it is incomplete.
func nonportableTree(root string) result {
	return result{path: root, skipped: true, unreadableTree: true, omission: "nonportable_path", warnings: []profile.Warning{{
		Path: root, Code: "nonportable_path", Message: "directory name looks like a Windows drive and cannot be part of a map; directory skipped",
	}}}
}
