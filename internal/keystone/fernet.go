/*

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package keystone

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrEmptyFernetKey indicates the Fernet key string is empty after trimming.
	ErrEmptyFernetKey = errors.New("empty fernet key")
	// ErrInvalidFernetKeyLength indicates the decoded Fernet key is not 32 bytes.
	ErrInvalidFernetKeyLength = errors.New("fernet key must decode to 32 bytes")
	// ErrFernetKeyDecode indicates the Fernet key string is not valid base64.
	ErrFernetKeyDecode = errors.New("failed to decode fernet key")
	// ErrFernetKeyGenerate indicates cryptographically secure random generation failed.
	ErrFernetKeyGenerate = errors.New("failed to read random bytes for fernet key generation")
)

// GenerateFernetKey returns a url-safe base64-encoded 32-byte Fernet key.
// cryptography.fernet requires the url-safe alphabet (- and _), not the
// standard base64 alphabet (+ and /).
func GenerateFernetKey() (string, error) {
	data := make([]byte, 32)
	_, err := rand.Read(data)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrFernetKeyGenerate, err)
	}

	return base64.URLEncoding.EncodeToString(data), nil
}

// NormalizeFernetKey re-encodes a Fernet key with the url-safe alphabet.
// Key material is preserved: standard-alphabet keys (+/) become url-safe (-_),
// and already-url-safe keys are unchanged. Returns the normalized key and
// whether the encoding changed.
func NormalizeFernetKey(key string) (string, bool, error) {
	original := key
	key = strings.TrimSpace(key)
	if key == "" {
		return "", false, ErrEmptyFernetKey
	}

	data, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		data, err = base64.URLEncoding.DecodeString(key)
		if err != nil {
			return "", false, fmt.Errorf("%w: %w", ErrFernetKeyDecode, err)
		}
	}

	if len(data) != 32 {
		return "", false, fmt.Errorf("%w: got %d", ErrInvalidFernetKeyLength, len(data))
	}

	normalized := base64.URLEncoding.EncodeToString(data)
	return normalized, normalized != original, nil
}
