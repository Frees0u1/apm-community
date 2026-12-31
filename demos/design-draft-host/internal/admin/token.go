package admin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// tokenFile is the name of the token file in the data folder.
const tokenFile = "token"

// LoadOrCreateToken returns the admin token of the data folder. At first start
// it creates <dataDir>/token with mode 0600 and O_EXCL. Later starts read the
// file. It refuses a file that is not a regular file, that has a mode wider
// than 0600 or that does not hold 64 lowercase hex characters.
func LoadOrCreateToken(dataDir string) (string, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dataDir, tokenFile)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, werr := f.WriteString(token + "\n")
		cerr := f.Close()
		if werr != nil || cerr != nil {
			os.Remove(path)
			return "", errors.Join(werr, cerr)
		}
		return token, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("token file %s is not a regular file", path)
	}
	if info.Mode().Perm()&^0o600 != 0 {
		return "", fmt.Errorf("token file %s has mode %v, want 0600", path, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token = strings.TrimSpace(string(data))
	if !tokenForm.MatchString(token) {
		return "", fmt.Errorf("token file %s is not 64 lowercase hex characters: delete the file to make a new token", path)
	}
	return token, nil
}

// tokenForm is the form of the token that the server writes. The admin page
// puts the token in an HTML attribute without escaping, so only this form is
// accepted.
var tokenForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

// tokenMatches compares two tokens in constant time. It hashes both values, so
// the comparison time does not depend on the length of the supplied value.
func tokenMatches(want, got string) bool {
	a := sha256.Sum256([]byte(want))
	b := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}
