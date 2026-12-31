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

package workflowcontroller

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const (
	imageOpenSSL = "alpine/openssl:3.5.10@sha256:72ac6c059a033219aa3360ed623af5f77e875f03e8ed652c6a122b40c940e272"

	digestsFile = "SHA256SUMS"

	listWhatThisJobBuilt = "find " + artifactDir + " -type f -newer " + packMark + ` -printf '%P\0' > ` + packList

	showFreeSpace = "df -h /tmp ."

	homeOfTheBuild = "/tmp/home-of-the-build"
	removeCaches   = `[ "$(realpath -m ` + homeOfTheBuild + `/.cache)" = ` + homeOfTheBuild + `/.cache ] || { echo "::error::Packing failed: the cache of the build is outside of ` + homeOfTheBuild + `"; exit 1; }
if [ -d ` + homeOfTheBuild + `/.cache ]; then
  chmod -R u+rwX ` + homeOfTheBuild + `/.cache
  rm -rf ` + homeOfTheBuild + `/.cache
fi`
	asNobody = "setpriv --reuid=65534 --regid=65534 --clear-groups --no-new-privs env HOME=" + homeOfTheBuild + " sh -e <<'COMMAND'"
)

var (
	imageRepository = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)
	publicKeysFile  = regexp.MustCompile(`^[A-Za-z0-9._/][A-Za-z0-9._/-]*$`)
)

func (s Spec) checkSignature(w WorkflowSpec) error {
	stage := w.Signature.Stage
	if stage == "" {
		return nil
	}

	at := slices.IndexFunc(s.Stages, func(declared citypes.DeclaredStage) bool { return declared.Name == stage })

	switch {
	case at < 0:
		return fmt.Errorf("workflow %q: signature.stage: stage %q not found", w.Name, stage)
	case at == len(s.Stages)-1:
		return fmt.Errorf("workflow %q: signature.stage: no stage after %q uses the signed files", w.Name, stage)
	case s.image == "":
		return fmt.Errorf("workflow %q: signature requires container, because the job stops all processes of the build before it signs", w.Name)
	}

	if uses := stageUses(s.Stages[at]); len(uses) > 0 {
		return fmt.Errorf("workflow %q: stage %q signs its files and must not use files from %s", w.Name, stage, strings.Join(uses, ", "))
	}

	for _, later := range s.Stages[at+1:] {
		for _, used := range stageUses(later) {
			if later.Publishes && !strings.HasPrefix(used, stage+"/") {
				return fmt.Errorf("workflow %q: stage %q publishes unsigned files from %s, only stage %q is signed", w.Name, later.Name, used, stage)
			}
		}
	}

	return w.checkImages(s.Stages[at], s.Stages[at+1:])
}

func (w WorkflowSpec) checkImages(signed citypes.DeclaredStage, later []citypes.DeclaredStage) error {
	images := imagesOf(signed)

	for _, stage := range later {
		for _, image := range imagesOf(stage) {
			if !slices.Contains(images, image) {
				return fmt.Errorf("workflow %q: stage %q publishes the image %s, and no substage of the signed stage %q prepares this image", w.Name, stage.Name, image, signed.Name)
			}
		}
	}

	switch {
	case len(images) == 0:
		return nil
	case len(images) > 1:
		return fmt.Errorf("workflow %q: stage %q prepares the images %s, and one stage can sign only one image", w.Name, signed.Name, strings.Join(images, ", "))
	case !imageRepository.MatchString(images[0]):
		return fmt.Errorf("workflow %q: %q in stage %q is not the repository of an image", w.Name, images[0], signed.Name)
	case w.Signature.ImageSigningKeySecret == "":
		return fmt.Errorf("workflow %q: signature.imageSigningKeySecret is missing. Stage %q builds the image %s, and an image always needs a signature with an Ed25519 key. "+
			"The command openssl genpkey -algorithm ed25519 creates the private key. Store the key as a secret and write the name of the secret to signature.imageSigningKeySecret", w.Name, signed.Name, images[0])
	}

	if file := imageSubstage(signed).PublicKeys; !publicKeysFile.MatchString(file) {
		return fmt.Errorf("workflow %q: publicKeys of the image %s in stage %q is %q, and only a path of letters, digits, dots, slashes, underscores and hyphens works", w.Name, images[0], signed.Name, file)
	}

	return nil
}

func imageSubstage(stage citypes.DeclaredStage) citypes.DeclaredSubstage {
	for _, substage := range stage.Substages {
		if substage.Image != "" {
			return substage
		}
	}

	return citypes.DeclaredSubstage{}
}

func imagesOf(stage citypes.DeclaredStage) []string {
	var images []string

	for _, substage := range stage.Substages {
		if substage.Image != "" && !slices.Contains(images, substage.Image) {
			images = append(images, substage.Image)
		}
	}

	return images
}

func signedDirectory(j job) string { return path.Join(citypes.SignedDir, j.id) }

func archiveOf(spec Spec, j job) string { return path.Join(carriedDir, "built-"+j.id+tarExt(spec)) }

func signedJobs(jobs []job) []string {
	var ids []string

	for _, j := range jobs {
		if j.signs {
			ids = append(ids, j.id)
		}
	}

	return ids
}

func writeUnprivilegedUser(b *strings.Builder) {
	fmt.Fprintf(b, `
      - name: Prepare an unprivileged user for the build
        run: |
          %[2]s
          mkdir %[1]s
          if [ -d "$HOME/.cache" ]; then
            mv "$HOME/.cache" %[1]s/
          fi
          cp -a "$HOME/." %[1]s
          chown -R 65534:65534 %[1]s .
          %[2]s
`, homeOfTheBuild, showFreeSpace)
}

func writeAsNobody(b *strings.Builder, script string) {
	writeIndented(b, asNobody+"\n"+strings.TrimSpace(script)+"\nCOMMAND")
}

func writeSignedPack(b *strings.Builder, spec Spec, j job) {
	b.WriteString(`
      - name: Stop all processes of the build
        run: kill -KILL -1 || true

      - name: Pack what this job built
        run: |
`)
	writeAsNobody(b, strings.Join([]string{showFreeSpace, removeCaches, listWhatThisJobBuilt, "mkdir -p " + carriedDir, packListedFiles(spec, j), showFreeSpace}, "\n"))
}

func packListedFiles(spec Spec, j job) string {
	return fmt.Sprintf("tar -c%sf %s -C %s --null --verbatim-files-from -T %s", tarZ(spec), archiveOf(spec, j), artifactDir, packList)
}

func signedImagesOf(j job) string { return path.Join(signedDirectory(j), path.Base(citypes.ImageDir)) }

func writeSign(b *strings.Builder, spec Spec, w WorkflowSpec, j job) {
	forImages := []string{"<image key>", "", "<sign image>", "", "<test image key>", "", "<compare image key>", ""}
	if j.image != "" {
		forImages = []string{
			"<image key>", "\n          IMAGE_SIGNING_KEY: ${{ secrets.<image secret> }}",
			"<sign image>", strings.ReplaceAll(signTheImage, "\n", "\n            "),
			"<test image key>", "\n            test_key <image secret> \"$IMAGE_SIGNING_KEY\"",
			"<compare image key>", "\n          forge-ci verify-key --secret <image secret> --signature <directory>/test-of-<image secret>.sig --public-keys <public keys>",
		}
	}

	step := strings.NewReplacer(forImages...).Replace(signStep)

	b.WriteString(strings.NewReplacer(
		"<key test>", citypes.KeyTest,
		"<public keys>", j.publicKeys,
		"<image secret>", w.Signature.ImageSigningKeySecret,
		"<image list>", citypes.ImageListFile,
		"<images>", citypes.ImageDir,
		"<image key pattern>", citypes.ImageKey,
		"<image keys>", citypes.ImageKeys,
		"<image list form>", citypes.ImageListForm,
		"<image platform form>", citypes.ImagePlatformForm,
		"<statement>", fmt.Sprintf(citypes.ImageStatement, j.image, `sha256:'"$digest"'`),
		"<signed images>", signedImagesOf(j),
		"<image>", imageOpenSSL,
		"<secret>", w.Signature.RegistrySigningKeySecret,
		"<repo>", spec.Repo,
		"<directory>", signedDirectory(j),
		"<digests>", digestsFile,
		"<archive>", archiveOf(spec, j),
		"<record>", recordDirectory(j),
		"<registry>", citypes.RegistryFile,
		"<upload>", spec.Actions.UploadArtifact,
		"<days>", strconv.Itoa(spec.Carry.Retention),
		"<job>", j.id,
	).Replace(step))
}

const (
	signTheImage = `
public_key() {
  [ -n "$2" ] || fail "secret $1 of <repo> is missing"
  printf '%s\n' "$2" | env -i /usr/bin/openssl pkey -pubout -out "$3" ||
    fail "secret $1 of <repo> is not a private key in PEM format"
}
public_key <secret> "$SIGNING_KEY" <directory>/registry.pem
public_key <image secret> "$IMAGE_SIGNING_KEY" <directory>/image.pem
if cmp -s <directory>/registry.pem <directory>/image.pem; then
  fail "the secrets <secret> and <image secret> of <repo> hold the same key, and images need an own key"
fi
rm <directory>/registry.pem <directory>/image.pem
if [ -f <image list> ]; then
  lint() {
    [ -f "$1" ] && [ ! -L "$1" ] || fail "$1 is missing or is no regular file"
    [ "$(tr -d '\0\n' < "$1" | wc -c)" -eq "$(wc -c < "$1")" ] || fail "$1 has a form that forge-ci never writes"
    key=$(grep -oE '<image key pattern>' "$1" | grep -vxE '<image keys>' | head -n 1 | tr -d '":')
    [ -z "$key" ] || fail "$1 has the unknown key $key, and forge-ci never writes this key"
    grep -qxE "$2" "$1" || fail "$1 has a form that forge-ci never writes"
  }
  digest_of() { sha256sum < "$1" | cut -c 1-64; }
  lint <image list> '<image list form>'
  digests=$(digest_of <image list>)
  for named in $(grep -oE '"digest":"sha256:[0-9a-f]{64}"' <image list> | cut -c 18-81); do
    lint "<images>/sha256-$named.json" '<image platform form>'
    computed=$(digest_of "<images>/sha256-$named.json")
    [ "$computed" = "$named" ] || fail "<images>/sha256-$named.json changed after the build"
    digests="$digests $computed"
  done
  mkdir <signed images>
  for digest in $digests; do
    signature="<signed images>/sha256-$digest.sig"
    printf '%s' '<statement>' > <signed images>/statement
    sign <image secret> "$IMAGE_SIGNING_KEY" <signed images>/statement "$signature"
    [ "$(wc -c < "$signature")" -eq 64 ] || fail "secret <image secret> of <repo> is not an Ed25519 key, and podman reads no other kind"
  done
  rm <signed images>/statement
else
  echo "This job wrote no <image list>, so it signs no image"
fi`

	signStep = `
      - name: Sign what this job built
        uses: docker://<image>
        env:
          LD_PRELOAD: ""
          LD_LIBRARY_PATH: ""
          SIGNING_KEY: ${{ secrets.<secret> }}<image key>
          SCRIPT: |
            set -eu
            export PATH=/usr/bin:/bin LC_ALL=C
            fail() {
              echo "::error::Signing failed: $1"
              exit 1
            }
            sign() {
              [ -n "$2" ] || fail "secret $1 of <repo> is missing"
              printf '%s\n' "$2" | env -i /usr/bin/openssl pkeyutl -sign -rawin -inkey /dev/stdin -in "$3" -out "$4" ||
                fail "secret $1 of <repo> is not a private key in PEM format"
            }
            rm -rf <directory>
            mkdir -p <directory><sign image>
            ls <archive> <record> > /dev/null
            find <archive> <record> -type f -print0 | sort -z | xargs -0 sha256sum > <directory>/<digests>
            cat <directory>/<digests>
            sign <secret> "$SIGNING_KEY" <directory>/<digests> <directory>/<digests>.sig
            if [ -f <registry> ]; then
              sign <secret> "$SIGNING_KEY" <registry> <directory>/index.json.sig
            fi
            test_key() {
              printf '%s' '<key test>' > <directory>/key-test
              sign "$1" "$2" <directory>/key-test "<directory>/test-of-$1.sig"
              rm <directory>/key-test
            }
            test_key <secret> "$SIGNING_KEY"<test image key>
        with:
          entrypoint: /bin/sh
          args: -c "eval \"$SCRIPT\""

      - name: Compare each private key with its public key
        run: |
          forge-ci verify-key --secret <secret> --signature <directory>/test-of-<secret>.sig --registry<compare image key>

      - name: Keep what this job built for the jobs after it
        uses: <upload>
        with:
          name: built-${{ github.run_id }}-<job>
          path: <archive>
          include-hidden-files: true
          if-no-files-found: error
          retention-days: <days>

      - name: Keep the signature of this job
        uses: <upload>
        with:
          name: signed-${{ github.run_id }}-<job>
          path: <directory>
          include-hidden-files: true
          if-no-files-found: error
          retention-days: <days>
`
)

func writeVerify(b *strings.Builder, spec Spec, signed job) {
	fmt.Fprintf(b, `
      - name: Bring back the signature of %[1]s
        uses: %[2]s
        with:
          name: signed-${{ github.run_id }}-%[1]s
          path: %[3]s

      - name: Verify the signature of %[1]s
        run: forge-ci verify --digests %[3]s/%[4]s %[5]s %[6]s
`, signed.id, spec.Actions.DownloadArtifact, signedDirectory(signed), digestsFile, archiveOf(spec, signed), recordDirectory(signed))
}

func writeUnpack(b *strings.Builder, spec Spec, j job) {
	archives := make([]string, 0, len(j.uses))
	for _, used := range j.uses {
		archives = append(archives, path.Join(carriedDir, "built-"+used+tarExt(spec)))
	}

	fmt.Fprintf(b, `
      - name: Unpack it
        run: |
          mkdir -p %[1]s
          for f in %[2]s; do
            [ -e "$f" ] || continue
            tar -xm%[3]sf "$f" -C %[1]s
          done
          if [ -n "$(find %[1]s ! -type f ! -type d)" ]; then
            echo "::error::Unpacking failed: only files and directories are allowed"
            exit 1
          fi
`, artifactDir, strings.Join(archives, " "), tarZ(spec))

	for _, before := range j.earlier {
		if before.signs {
			fmt.Fprintf(b, `          if [ -f %[1]s/index.json.sig ]; then
            cp %[1]s/index.json.sig %[2]s.sig
          fi
`, signedDirectory(before), citypes.RegistryFile)
		}

		if before.image != "" {
			fmt.Fprintf(b, `          if [ -d %[1]s ]; then
            cp %[1]s/*.sig %[2]s/
          fi
`, signedImagesOf(before), citypes.ImageDir)
		}
	}
}
