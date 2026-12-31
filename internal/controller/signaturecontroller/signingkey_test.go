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
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alexandremahdhaoui/forge-ci/internal/adapter/fsadapter"
	"github.com/alexandremahdhaoui/forge-ci/internal/controller/signaturecontroller"
	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
	"github.com/alexandremahdhaoui/forge/pkg/engineregistry"
	"github.com/alexandremahdhaoui/forge/pkg/registrytest"
)

const (
	keyTest   = "signed/test-of-KEY.sig"
	imageKeys = "factory/image-keys.pem"
)

func signedKeyTest(t *testing.T, key registrytest.Key) {
	t.Helper()
	t.Chdir(t.TempDir())
	write(t, keyTest, string(key.Sign(t, []byte(citypes.KeyTest))))
}

func TestTheKeyOfTheRegistryBelongsToTheFirstPublicKeyOfForge(t *testing.T) {
	first, second := registrytest.NewKey(t), registrytest.NewEd25519Key(t)
	known := func() (engineregistry.Keys, error) { return slices.Concat(first.PublicKeys, second.PublicKeys), nil }

	signedKeyTest(t, first)
	require.NoError(t, signaturecontroller.New(fsadapter.New(), known).VerifyRegistryKey("KEY", keyTest))

	signedKeyTest(t, second)

	err := signaturecontroller.New(fsadapter.New(), known).VerifyRegistryKey("KEY", keyTest)
	require.ErrorIs(t, err, signaturecontroller.ErrKeyPair)
	require.ErrorContains(t, err, "the secret KEY ")
	require.ErrorContains(t, err, "the first key in pkg/engineregistry/public-keys.pem of forge")

	missing := errors.New("no key")
	err = signaturecontroller.New(fsadapter.New(), func() (engineregistry.Keys, error) { return nil, missing }).VerifyRegistryKey("KEY", keyTest)
	require.ErrorIs(t, err, missing)
}

func TestTheKeyForImagesBelongsToAnEd25519KeyOfItsFile(t *testing.T) {
	images, other, registry := registrytest.NewEd25519Key(t), registrytest.NewEd25519Key(t), registrytest.NewKey(t)
	forImages := signaturecontroller.New(fsadapter.New(), nil)

	for name, test := range map[string]struct {
		key  registrytest.Key
		file string
		want []string
	}{
		"the only key":                              {key: images, file: images.PublicPEM},
		"the second key":                            {key: images, file: other.PublicPEM + images.PublicPEM},
		"a key that the file does not hold":         {key: other, file: images.PublicPEM, want: []string{"the secret KEY ", imageKeys}},
		"a key that podman cannot read":             {key: registry, file: registry.PublicPEM + images.PublicPEM, want: []string{"the secret KEY ", imageKeys}},
		"a file without a key that podman can read": {key: images, file: registry.PublicPEM, want: []string{imageKeys + " holds no Ed25519 key, and podman reads no other kind"}},
		"an empty file":                             {key: images, want: []string{imageKeys + " is empty"}},
	} {
		t.Run(name, func(t *testing.T) {
			signedKeyTest(t, test.key)
			write(t, imageKeys, test.file)

			err := forImages.VerifyImageKey("KEY", keyTest, imageKeys)
			require.Equal(t, len(test.want) > 0, err != nil, "%v", err)

			for _, want := range test.want {
				require.ErrorContains(t, err, want)
			}
		})
	}

	signedKeyTest(t, images)
	require.ErrorIs(t, forImages.VerifyImageKey("KEY", keyTest, imageKeys), os.ErrNotExist)
	write(t, imageKeys, images.PublicPEM)
	require.ErrorIs(t, forImages.VerifyImageKey("KEY", "signed/none.sig", imageKeys), os.ErrNotExist)
}
