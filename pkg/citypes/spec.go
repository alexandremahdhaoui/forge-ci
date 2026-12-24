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

package citypes

import "fmt"

func SpecString(spec map[string]any, key string) (string, error) {
	value, declared := spec[key]
	if !declared || value == nil {
		return "", nil
	}

	text, isString := value.(string)
	if !isString {
		return "", fmt.Errorf("reading spec.%s: a string is required, the spec holds a %T", key, value)
	}

	return text, nil
}

func SpecBool(spec map[string]any, key string) (bool, error) {
	value, declared := spec[key]
	if !declared || value == nil {
		return false, nil
	}

	flag, isBool := value.(bool)
	if !isBool {
		return false, fmt.Errorf("reading spec.%s: a bool is required, the spec holds a %T", key, value)
	}

	return flag, nil
}

func SpecMap(spec map[string]any, key string) (map[string]any, error) {
	value, declared := spec[key]
	if !declared || value == nil {
		return nil, nil
	}

	held, isMap := value.(map[string]any)
	if !isMap {
		return nil, fmt.Errorf("reading spec.%s: a map is required, the spec holds a %T", key, value)
	}

	return held, nil
}

func SpecStringSlice(spec map[string]any, key string) ([]string, error) {
	value, declared := spec[key]
	if !declared || value == nil {
		return nil, nil
	}

	held, isList := value.([]any)
	if !isList {
		return nil, fmt.Errorf(
			"reading spec.%s: a list of strings is required, the spec holds a %T", key, value)
	}

	out := make([]string, 0, len(held))

	for index, entry := range held {
		text, isString := entry.(string)
		if !isString {
			return nil, fmt.Errorf(
				"reading spec.%s[%d]: a string is required, the spec holds a %T", key, index, entry)
		}

		out = append(out, text)
	}

	return out, nil
}
