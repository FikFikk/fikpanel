//go:build !unix

package mailserver

// chownToAnyGroup merupakan no-op pada sistem operasi non-Unix (Windows).
func chownToAnyGroup(_ string, _ ...string) {}

// chownToUserAndGroup merupakan no-op pada sistem operasi non-Unix (Windows).
func chownToUserAndGroup(_, _, _ string) {}

// chownVmailPath merupakan no-op pada sistem operasi non-Unix (Windows).
func chownVmailPath(_ string) {}

// chownVmailRecursive merupakan no-op pada sistem operasi non-Unix (Windows).
func chownVmailRecursive(_ string) {}
