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

package execadapter

import (
	"bytes"
	"cmp"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

const shortestSecret = 8

type liveLog struct {
	mu  sync.Mutex
	out io.Writer
}

type liveLines struct {
	log    *liveLog
	prefix string
	hide   *strings.Replacer
	rest   []byte
}

func NewLive(out io.Writer) OS {
	return OS{live: &liveLog{out: out}}
}

func (l *liveLog) lines(dir string, hide *strings.Replacer) *liveLines {
	return &liveLines{log: l, prefix: filepath.Base(dir) + " | ", hide: hide}
}

func (l *liveLines) Write(p []byte) (int, error) {
	end := bytes.LastIndexByte(p, '\n') + 1
	l.rest = append(l.rest, p[:end]...)

	if end > 0 {
		l.show(string(l.rest))
		l.rest = l.rest[:0]
	}

	l.rest = append(l.rest, p[end:]...)

	return len(p), nil
}

func (l *liveLines) end() {
	if len(l.rest) > 0 {
		l.show(string(l.rest) + "\n")
	}
}

func (l *liveLines) show(lines string) {
	var shown strings.Builder

	for line := range strings.Lines(lines) {
		shown.WriteString(l.prefix + l.hide.Replace(line))
	}

	l.log.mu.Lock()
	defer l.log.mu.Unlock()

	_, _ = io.WriteString(l.log.out, shown.String())
}

func secretsOf(environment []string) *strings.Replacer {
	var secrets []string

	for _, variable := range environment {
		name, value, _ := strings.Cut(variable, "=")
		if !namesASecret(name) {
			continue
		}

		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) >= shortestSecret {
				secrets = append(secrets, line)
			}
		}
	}

	slices.SortFunc(secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })

	var pairs []string
	for _, secret := range secrets {
		pairs = append(pairs, secret, citypes.Redacted)
	}

	return strings.NewReplacer(pairs...)
}

func namesASecret(name string) bool {
	return slices.ContainsFunc([]string{"TOKEN", "SECRET", "PASSWORD", "KEY"}, func(end string) bool {
		return strings.HasSuffix(strings.ToUpper(name), end)
	})
}
