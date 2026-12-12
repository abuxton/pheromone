package devops

import "testing"

func TestValidateArgs_AcceptsRealisticNames(t *testing.T) {
	ok := []string{
		"nginx", "docker.io", "python3.11", "libc6=2.36-9+deb12u4", "postgresql@15",
		"gcc-c++", "kernel-devel-6.8.0", "pheromone-agent.service", "container_name",
		"origin", "main", "feature/ADR-020-x", "release/1.2", "git@github.com:org/repo.git",
		"https://github.com/org/repo.git",
	}
	for _, v := range ok {
		if err := validateArgs("value", v); err != nil {
			t.Errorf("validateArgs(%q) = %v, want nil", v, err)
		}
	}
}

func TestValidateArgs_RejectsUnsafe(t *testing.T) {
	bad := []string{"", "-o", "--purge", "a b", "x;y", "$(id)", "`id`", "a|b", "a&b", "a>b", "a\nb", "../../etc"}
	for _, v := range bad {
		if err := validateArgs("value", v); err == nil {
			t.Errorf("validateArgs(%q) = nil, want error", v)
		}
	}
}
