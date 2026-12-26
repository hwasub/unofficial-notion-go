//go:build !unix

package notion

import "io/fs"

// Elsewhere the directory for temporary files belongs to one user.
func ownedByCurrentUser(fs.FileInfo) bool { return true }
