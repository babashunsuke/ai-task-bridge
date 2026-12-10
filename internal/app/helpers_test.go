package app_test

import "os"

func writeFileErr(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o600)
}
