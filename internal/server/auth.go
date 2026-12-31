package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Hashed passwords are stored on disk.
var (
	authPath      string = ".gofit/auth"
	validUsername        = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

const (
	minPasswordLen = 1
	maxPasswordLen = 128
	saltSizeBytes  = 16
	hashVersionV1  = "v1"
)

func initAuth() {
	if _, err := os.Stat(authPath); err != nil {
		if err := os.MkdirAll(authPath, 0700); err != nil {
			log.Fatal(err)
		}
	}
}

func validateCredentials(creds Credentials) error {
	if !validUsername.MatchString(creds.Username) {
		return errors.New("invalid username")
	}
	if len(creds.Password) < minPasswordLen || len(creds.Password) > maxPasswordLen {
		return errors.New("invalid password length")
	}
	return nil
}

func userAuthFile(username string) (string, error) {
	if !validUsername.MatchString(username) {
		return "", errors.New("invalid username")
	}
	baseAbs, err := filepath.Abs(authPath)
	if err != nil {
		return "", err
	}
	target := filepath.Join(baseAbs, username)
	rel, err := filepath.Rel(baseAbs, target)
	if err != nil || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		return "", errors.New("invalid username path")
	}
	return target, nil
}

func hashAndStore(creds Credentials) error {
	if err := validateCredentials(creds); err != nil {
		return err
	}
	filePath, err := userAuthFile(creds.Username)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(authPath, 0700); err != nil {
		return err
	}
	salt := make([]byte, saltSizeBytes)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(creds.Password), salt, 1, 46*1024, 1, 32)
	encoded := fmt.Sprintf("%s$%s$%s", hashVersionV1, hex.EncodeToString(salt), hex.EncodeToString(key))

	// Use O_CREATE|O_EXCL to prevent TOCTOU race conditions on duplicate registration.
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("registration failed")
		}
		return err
	}
	if _, err := f.WriteString(encoded); err != nil {
		_ = f.Close()
		_ = os.Remove(filePath)
		return err
	}
	return f.Close()
}

func auth(creds Credentials) error {
	if err := validateCredentials(creds); err != nil {
		return errors.New("invalid credentials")
	}
	filePath, err := userAuthFile(creds.Username)
	if err != nil {
		return errors.New("invalid credentials")
	}
	stored, err := os.ReadFile(filePath)
	if err != nil {
		return errors.New("invalid credentials")
	}

	// Support v1 random-salted format: v1$<hex-salt>$<hex-hash>
	parts := strings.Split(string(stored), "$")
	if len(parts) == 3 && parts[0] == hashVersionV1 {
		salt, errSalt := hex.DecodeString(parts[1])
		expectedKey, errHash := hex.DecodeString(parts[2])
		if errSalt == nil && errHash == nil && len(salt) > 0 && len(expectedKey) == 32 {
			derived := argon2.IDKey([]byte(creds.Password), salt, 1, 46*1024, 1, 32)
			if subtle.ConstantTimeCompare(derived, expectedKey) == 1 {
				return nil
			}
			return errors.New("invalid credentials")
		}
	}

	// Backward compatibility for legacy raw 32-byte hashes salted with username.
	if len(stored) == 32 {
		derived := argon2.IDKey([]byte(creds.Password), []byte(creds.Username), 1, 46*1024, 1, 32)
		if subtle.ConstantTimeCompare(derived, stored) == 1 {
			return nil
		}
	}
	return errors.New("invalid credentials")
}

// authExists checks if a username is already taken
func authExists(creds Credentials) bool {
	filePath, err := userAuthFile(creds.Username)
	if err != nil {
		return false
	}
	_, err = os.Stat(filePath)
	return err == nil
}

