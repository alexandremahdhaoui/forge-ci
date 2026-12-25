// Copyright 2026 Alexandre Mahdhaoui
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package signaturecontroller_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/signaturecontroller"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

const (
	digests = "signed/SHA256SUMS"
	archive = "carried/built.tar"
	records = "records/abc/build"
)

func write(t *testing.T, file, content string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
}

func signedFiles(t *testing.T, key registrytest.Key) {
	t.Helper()
	t.Chdir(t.TempDir())

	write(t, archive, "programs")
	write(t, records+"/unit.json", "{}")

	list := fmt.Sprintf("%x  %s\n%x  %s/unit.json\n", sha256.Sum256([]byte("programs")), archive, sha256.Sum256([]byte("{}")), records)
	write(t, digests, list)
	write(t, digests+".sig", string(key.Sign(t, []byte(list))[engineregistry.SignatureFile]))
}

func TestVerifyAcceptsOnlyTheExactFilesThatTheNewestKeySigned(t *testing.T) {
	key, old := registrytest.NewKey(t), registrytest.NewKey(t)
	known := engineregistry.Keys{Ed25519: append(key.PublicKeys.Ed25519, old.PublicKeys.Ed25519...)}

	for name, test := range map[string]struct {
		key    registrytest.Key
		change func(t *testing.T)
		want   error
		says   string
	}{
		"unchanged files": {key: key, change: func(*testing.T) {}},
		"an old key":      {key: old, change: func(*testing.T) {}, want: signaturecontroller.ErrSignature},
		"a changed list": {
			key: key, change: func(t *testing.T) { write(t, digests, "") }, want: signaturecontroller.ErrSignature,
		},
		"a changed program": {
			key: key, change: func(t *testing.T) { write(t, archive, "evil") },
			want: signaturecontroller.ErrDigests, says: "verifying signed/SHA256SUMS: digest mismatch: carried/built.tar",
		},
		"an additional record": {
			key: key, change: func(t *testing.T) { write(t, records+"/evil.json", "{}") },
			want: signaturecontroller.ErrDigests, says: "records/abc/build/evil.json",
		},
		"a missing record": {
			key: key, change: func(t *testing.T) { require.NoError(t, os.Remove(records+"/unit.json")) },
			want: signaturecontroller.ErrDigests, says: "records/abc/build/unit.json",
		},
		"no signature": {
			key: key, change: func(t *testing.T) { require.NoError(t, os.Remove(digests+".sig")) }, want: os.ErrNotExist,
		},
	} {
		t.Run(name, func(t *testing.T) {
			signedFiles(t, test.key)
			test.change(t)

			err := signaturecontroller.New(fsadapter.New(), func() (engineregistry.Keys, error) { return known, nil }).
				Verify(digests, []string{archive, records})
			require.ErrorIs(t, err, test.want)

			if test.says != "" {
				require.ErrorContains(t, err, test.says)
			}
		})
	}
}

func TestVerifyFailsWhenNoPublicKeyIsKnown(t *testing.T) {
	signedFiles(t, registrytest.NewKey(t))

	missing := errors.New("no key")
	err := signaturecontroller.New(fsadapter.New(), func() (engineregistry.Keys, error) { return engineregistry.Keys{}, missing }).
		Verify(digests, []string{archive, records})
	require.ErrorIs(t, err, missing)
}
