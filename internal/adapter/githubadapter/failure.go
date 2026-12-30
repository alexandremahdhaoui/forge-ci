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

package githubadapter

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
)

var errBrokenAnswer = errors.New("the connection broke inside of the answer")

type StatusError struct {
	Status int
	Answer string
}

func (e *StatusError) Error() string { return fmt.Sprintf("status %d: %s", e.Status, e.Answer) }

func MayPass(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	var refused *StatusError
	if errors.As(err, &refused) {
		return refused.Status >= http.StatusInternalServerError && refused.Status <= 599
	}

	var broken net.Error

	return errors.As(err, &broken) || errors.Is(err, errBrokenAnswer)
}

func IsNameTaken(err error) bool {
	var refused *StatusError

	return errors.As(err, &refused) && refused.Status == http.StatusUnprocessableEntity && strings.Contains(refused.Answer, "already_exists")
}
