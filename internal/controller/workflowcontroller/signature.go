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

	return nil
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

func writeSign(b *strings.Builder, spec Spec, w WorkflowSpec, j job) {
	b.WriteString(strings.NewReplacer(
		"<image>", imageOpenSSL,
		"<secret>", w.Signature.Secret,
		"<repo>", spec.Repo,
		"<directory>", signedDirectory(j),
		"<digests>", digestsFile,
		"<archive>", archiveOf(spec, j),
		"<record>", recordDirectory(j),
		"<registry>", citypes.RegistryFile,
		"<upload>", spec.Actions.UploadArtifact,
		"<days>", strconv.Itoa(spec.Carry.Retention),
		"<job>", j.id,
	).Replace(`
      - name: Sign what this job built
        uses: docker://<image>
        env:
          LD_PRELOAD: ""
          LD_LIBRARY_PATH: ""
          SIGNING_KEY: ${{ secrets.<secret> }}
          SCRIPT: |
            set -eu
            export PATH=/usr/bin:/bin LC_ALL=C
            sign() {
              printf '%s\n' "$SIGNING_KEY" | env -i /usr/bin/openssl pkeyutl -sign -rawin -inkey /dev/stdin -in "$1" -out "$2" ||
                { echo "::error::Signing failed: secret <secret> of <repo> is not a private key in PEM format"; exit 1; }
            }
            if [ -z "$SIGNING_KEY" ]; then
              echo "::error::Signing failed: secret <secret> of <repo> is missing"
              exit 1
            fi
            rm -rf <directory>
            mkdir -p <directory>
            ls <archive> <record> > /dev/null
            find <archive> <record> -type f -print0 | sort -z | xargs -0 sha256sum > <directory>/<digests>
            cat <directory>/<digests>
            sign <directory>/<digests> <directory>/<digests>.sig
            if [ -f <registry> ]; then
              sign <registry> <directory>/index.json.sig
            fi
        with:
          entrypoint: /bin/sh
          args: -c "eval \"$SCRIPT\""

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
`))
}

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
	}
}
