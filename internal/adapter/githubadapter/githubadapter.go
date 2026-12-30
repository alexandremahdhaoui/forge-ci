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
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/crypto/nacl/box"

	"github.com/alexandremahdhaoui/forge-ci/pkg/citypes"
)

type API interface {
	PublicKey(ctx context.Context, repo string) (keyID, keyB64 string, err error)
	SecretExists(ctx context.Context, repo, name string) (bool, error)
	PutSecret(ctx context.Context, repo, name, keyID, sealedB64 string) error
	WorkflowState(ctx context.Context, repo, workflowFile string) (string, error)
	EnableWorkflow(ctx context.Context, repo, workflowFile string) error
	Dispatch(ctx context.Context, repo, workflowFile, ref string, inputs map[string]string) error
	ListRuns(ctx context.Context, repo, workflowFile string, createdAfter time.Time) ([]RunInfo, error)
	Run(ctx context.Context, repo string, id int64) (RunInfo, error)
	IsPrivate(ctx context.Context, repo string) (bool, error)
	Releases(ctx context.Context, repo string) ([]Release, error)
	Assets(ctx context.Context, repo string, release int64) ([]Asset, error)
	DeleteAsset(ctx context.Context, repo string, id int64) error
	FilesNamed(ctx context.Context, repo, commit, name string) (map[string][]byte, error)
	ReleaseByTag(ctx context.Context, repo, tag string) (Release, bool, error)
	CreateDraftRelease(ctx context.Context, repo, tag string) (Release, error)
	PublishRelease(ctx context.Context, repo string, id int64) (Release, error)
	UploadAsset(ctx context.Context, uploadURL, file, name string) error
}

type RunInfo struct {
	ID           int64
	DisplayTitle string
	Status       string
	Conclusion   string
	HTMLURL      string
}

var ErrNotFound = errors.New("not found on the remote")

var ErrInactive = errors.New("on the remote but not active yet")

const inactiveMarker = "not active"

type Client struct {
	client *http.Client
	base   string
	token  citypes.Secret
}

var _ API = (*Client)(nil)

func New(client *http.Client, base string, token citypes.Secret) *Client {
	if client == nil {
		client = http.DefaultClient
	}

	if base == "" {
		base = "https://api.github.com"
	}

	return &Client{client: client, base: base, token: token}
}

func Seal(publicKeyB64 string, value citypes.Secret) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKeyB64)
	if err != nil {
		return "", fmt.Errorf("decoding the repo public key: %w", err)
	}

	if len(raw) != 32 {
		return "", fmt.Errorf("decoding the repo public key: got %d bytes, want 32", len(raw))
	}

	var key [32]byte

	copy(key[:], raw)

	sealed, err := box.SealAnonymous(nil, []byte(value), &key, rand.Reader)
	if err != nil {
		return "", fmt.Errorf("sealing the secret: %w", err)
	}

	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *Client) PublicKey(ctx context.Context, repo string) (string, string, error) {
	var out struct {
		KeyID string `json:"key_id"`
		Key   string `json:"key"`
	}

	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/secrets/public-key", repo), nil, &out)
	if err != nil {
		return "", "", fmt.Errorf("fetching the Actions public key of %q: %w", repo, err)
	}

	return out.KeyID, out.Key, nil
}

func (c *Client) IsPrivate(ctx context.Context, repo string) (bool, error) {
	var out struct {
		Private *bool `json:"private"`
	}

	if err := c.do(ctx, http.MethodGet, "/repos/"+repo, nil, &out); err != nil {
		return false, fmt.Errorf("asking whether %q is private: %w", repo, err)
	}

	if out.Private == nil {
		return false, fmt.Errorf("asking whether %q is private: the answer does not say it", repo)
	}

	return *out.Private, nil
}

func (c *Client) SecretExists(ctx context.Context, repo, name string) (bool, error) {
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/secrets/%s", repo, name), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("reading whether secret %q exists on %q: %w", name, repo, err)
	}

	return true, nil
}

func (c *Client) PutSecret(ctx context.Context, repo, name, keyID, sealedB64 string) error {
	in := map[string]string{"encrypted_value": sealedB64, "key_id": keyID}

	err := c.do(ctx, http.MethodPut, fmt.Sprintf("/repos/%s/actions/secrets/%s", repo, name), in, nil)
	if err != nil {
		return fmt.Errorf("putting secret %q on %q: %w", name, repo, err)
	}

	return nil
}

const StateActive = "active"

func (c *Client) WorkflowState(ctx context.Context, repo, workflowFile string) (string, error) {
	var out struct {
		State string `json:"state"`
	}

	err := c.do(ctx, http.MethodGet,
		fmt.Sprintf("/repos/%s/actions/workflows/%s", repo, workflowFile), nil, &out)
	if err != nil {
		return "", fmt.Errorf("reading the state of workflow %q on %q: %w", workflowFile, repo, err)
	}

	return out.State, nil
}

func (c *Client) EnableWorkflow(ctx context.Context, repo, workflowFile string) error {
	err := c.do(ctx, http.MethodPut,
		fmt.Sprintf("/repos/%s/actions/workflows/%s/enable", repo, workflowFile), nil, nil)
	if err != nil {
		return fmt.Errorf("enabling workflow %q on %q: %w", workflowFile, repo, err)
	}

	return nil
}

func (c *Client) Dispatch(
	ctx context.Context, repo, workflowFile, ref string, inputs map[string]string,
) error {
	if inputs == nil {
		inputs = map[string]string{}
	}

	in := map[string]any{"ref": ref, "inputs": inputs}

	err := c.do(ctx, http.MethodPost,
		fmt.Sprintf("/repos/%s/actions/workflows/%s/dispatches", repo, workflowFile), in, nil)
	if err != nil {
		return fmt.Errorf("dispatching workflow %q on %q: %w", workflowFile, repo, err)
	}

	return nil
}

func (c *Client) ListRuns(
	ctx context.Context, repo, workflowFile string, createdAfter time.Time,
) ([]RunInfo, error) {
	var out struct {
		WorkflowRuns []wireRun `json:"workflow_runs"`
	}

	query := url.Values{}
	query.Set("event", "workflow_dispatch")
	query.Set("created", ">="+createdAfter.UTC().Format(time.RFC3339))

	path := fmt.Sprintf("/repos/%s/actions/workflows/%s/runs?%s", repo, workflowFile, query.Encode())

	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, fmt.Errorf("listing runs of workflow %q on %q: %w", workflowFile, repo, err)
	}

	runs := make([]RunInfo, 0, len(out.WorkflowRuns))
	for _, r := range out.WorkflowRuns {
		runs = append(runs, r.info())
	}

	return runs, nil
}

func (c *Client) Run(ctx context.Context, repo string, id int64) (RunInfo, error) {
	var out wireRun

	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs/%d", repo, id), nil, &out)
	if err != nil {
		return RunInfo{}, fmt.Errorf("fetching run %d on %q: %w", id, repo, err)
	}

	return out.info(), nil
}

type wireRun struct {
	ID           int64  `json:"id"`
	DisplayTitle string `json:"display_title"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	HTMLURL      string `json:"html_url"`
}

func (w wireRun) info() RunInfo {
	return RunInfo(w)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var (
		body        []byte
		contentType string
	)

	if in != nil {
		payload, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encoding the request: %w", err)
		}

		body, contentType = payload, "application/json"
	}

	return c.send(ctx, method, c.base+path, contentType, body, out)
}

func (c *Client) send(
	ctx context.Context, method, target, contentType string, body []byte, out any,
) error {
	var reader io.Reader

	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("building the request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+string(c.token))

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("sending the request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		excerpt, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		excerpt = bytes.TrimSpace(excerpt)

		if resp.StatusCode == http.StatusForbidden && bytes.Contains(excerpt, []byte(inactiveMarker)) {
			return fmt.Errorf("%w: %s", ErrInactive, excerpt)
		}

		return &StatusError{Status: resp.StatusCode, Answer: string(excerpt)}
	}

	if out == nil {
		return nil
	}

	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: %w", errBrokenAnswer, err)
	}

	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("decoding the answer: %w", err)
	}

	return nil
}
