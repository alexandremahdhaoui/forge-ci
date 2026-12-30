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

package workflowcontroller_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexandremahdhaoui/forge-ci/internal/controller/workflowcontroller"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/fsadaptermock"
	"github.com/alexandremahdhaoui/forge-ci/internal/mocks/licenseadaptermock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const licenseOfTheRepository = `# Copyright 2019 Another Holder
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

`

func filesDeclaredWith(t *testing.T, copyright string, workflows ...any) map[string]string {
	t.Helper()

	licenses := licenseadaptermock.NewMockLicenses(t)
	licenses.EXPECT().Copyright("/a/workspace/r").Return(copyright, nil)

	c, err := workflowcontroller.New(unusedAPI(t), fsadaptermock.NewMockFS(t), licenses, time.Now, time.Sleep)
	require.NoError(t, err)

	spec := specMap(t)
	spec["workflows"] = workflows

	out, err := c.Declare(spec, "/a/workspace", nil, nil)
	require.NoError(t, err)

	files := map[string]string{}

	for _, r := range out.Resources {
		if content, isFile := r.Spec["content"].(string); isFile {
			files[strings.TrimSuffix(filepath.Base(r.Name), ".yaml")] = content
		}
	}

	return files
}

func TestEveryWorkflowStartsWithTheLicenseOfItsRepository(t *testing.T) {
	t.Parallel()

	workflows := []any{
		map[string]any{"name": "release", "kind": "release", "secret": "S"},
		map[string]any{"name": "commented", "kind": "release", "secret": "S", "header": "# Why this workflow exists.\n"},
		map[string]any{"name": "own", "content": "on: push\n"},
	}

	without := filesDeclaredWith(t, "", workflows...)
	with := filesDeclaredWith(t, "Copyright 2019 Another Holder", workflows...)

	require.Len(t, with, 4)

	for name, content := range without {
		assert.NotContains(t, content, "Licensed under", name)
		assert.Equal(t, licenseOfTheRepository+content, with[name], name)
	}

	assert.Contains(t, with["commented"], "# limitations under the License.\n\n# Why this workflow exists.\n")
}

func TestAFileNeverGetsASecondLicense(t *testing.T) {
	t.Parallel()

	for name, header := range map[string]string{
		"the same license":                    licenseOfTheRepository,
		"the same license below a comment":    "# Why this workflow exists.\n\n" + licenseOfTheRepository,
		"the same license of another year":    strings.Replace(licenseOfTheRepository, "2019", "2026", 1),
		"a short license":                     "# SPDX-License-Identifier: Apache-2.0\n",
		"a short license with a holder":       "# SPDX-FileCopyrightText: 2020 Someone\n# SPDX-License-Identifier: MIT\n",
		"only the copyright line of a person": "#Copyright (c) 2020 Someone, MIT\n",
		"a license below the document start":  "---\n# Copyright (c) 2020 Someone, MIT\n",
		"a short license below the start":     "--- # the workflow\n# SPDX-License-Identifier: MIT\n",
		"a license below a YAML directive":    "%YAML 1.2\n---\n# Copyright 2020 Someone\n",
		"a license after a byte order mark":   "\ufeff# Copyright 2020 Someone\n",
		"a copyright sign without the word":   "# © 2020 Someone, MIT\n",
		"a copyright line without a year":     "# Copyright Someone\n#\n# Permission is hereby granted, free of charge\n",
		"a copyright line with a colon":       "# Copyright: (c) Someone\n",
		"a copyright line with a small word":  "# Copyright by Someone 2020\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			content := header + "on: push\n"
			files := filesDeclaredWith(t, "Copyright 2019 Another Holder", map[string]any{"name": "own", "content": content})
			assert.Equal(t, content, files["own"])
		})
	}
}

func TestAWordAboutLicensesIsNoLicense(t *testing.T) {
	t.Parallel()

	for name, content := range map[string]string{
		"in an own comment": "# This workflow looks for a wrong license. Copyright lines matter too.\non: push\n",
		"in a command":      "on: push\nrun: |\n  # Copyright 2020 Someone\n",
		"below the start":   "---\n# Copyright lines are the topic of this workflow.\non: push\n",
		"in a list":         "# (a) build\n# (b) test\n# (c) publish\non: push\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			files := filesDeclaredWith(t, "Copyright 2019 Another Holder", map[string]any{"name": "own", "content": content})
			assert.Equal(t, licenseOfTheRepository+content, files["own"])
		})
	}
}

func TestAnUnreadableLicenseStopsTheDeclaration(t *testing.T) {
	t.Parallel()

	licenses := licenseadaptermock.NewMockLicenses(t)
	licenses.EXPECT().Copyright("/a/workspace/r").Return("", os.ErrPermission)

	c, err := workflowcontroller.New(unusedAPI(t), fsadaptermock.NewMockFS(t), licenses, time.Now, time.Sleep)
	require.NoError(t, err)

	_, err = c.Declare(specMap(t), "/a/workspace", nil, nil)
	require.ErrorContains(t, err, "reading the license for the workflow files of r")
	assert.True(t, errors.Is(err, os.ErrPermission))
}
