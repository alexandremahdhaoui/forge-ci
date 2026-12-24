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

package statecontroller_test

import (
	"errors"

	"github.com/stretchr/testify/mock"
)

var errBoom = errors.New("boom")

func mock1() any { return mock.Anything }
func mock2() any { return mock.Anything }
func mock3() any { return mock.Anything }
