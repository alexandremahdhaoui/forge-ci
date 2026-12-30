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
	"io"
	"path/filepath"
	"strings"
	"sync"
)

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

func NewLive(out io.Writer, secretNames ...string) OS {
	return OS{live: &liveLog{out: out}, secretNames: secretNames}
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
