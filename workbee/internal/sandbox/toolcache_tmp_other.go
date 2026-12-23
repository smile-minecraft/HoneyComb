//go:build !darwin

package sandbox

func prepareToolCacheTmpAlias(projectDir, tmpDir string) (string, error) {
	return "", nil
}

func validToolCacheTmpAlias(projectDir, alias string) bool {
	return alias == ""
}

func removeToolCacheTmpAlias(projectDir string) bool { return false }

func cleanupToolCacheTmpAlias(projectDir string) {}
