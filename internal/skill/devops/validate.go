package devops

import (
	"fmt"
	"regexp"
)

// safeArgRe matches values that are safe to pass as positional command-line
// arguments: they must start with a letter or digit (so they cannot be read as
// an option such as "--purge" or "--upload-pack=…") and contain no whitespace
// or shell metacharacters. It admits package specs (libc6=2.36-9, gcc-c++,
// postgresql@15), systemd units, git refs (feature/x) and git URLs
// (https://…, git@host:org/repo.git).
var safeArgRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+:@=~/-]*$`)

// validateArgs returns an error naming the first value that is not safe to
// pass to a subprocess as a positional argument. kind describes the value for
// the error message, e.g. "package name".
func validateArgs(kind string, values ...string) error {
	for _, v := range values {
		if !safeArgRe.MatchString(v) {
			return fmt.Errorf("devops-tools: invalid %s %q: must start with a letter or digit and contain only letters, digits and . _ + : @ = ~ / -", kind, v)
		}
	}
	return nil
}
