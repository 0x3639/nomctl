// Package nodeupgrade installs verified go-zenon and signed v0.0.x releases and
// builds source upgrades with restore-point and storage-engine protection.
package nodeupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/0x3639/nomctl/internal/validator"
)

// ErrNoReleases means the repository has no release the client accepts.
var ErrNoReleases = errors.New("no published releases found")

const (
	SignedRepository   = validator.SignedReleaseRepo
	ReleaseRepository  = validator.GoZenonReleaseRepo
	SigningFingerprint = "310A0EAEA8449754CF17E8BBF6B82D1155879DAB"
	keyURL             = "https://github.com/0x3639.gpg"
	checksumName       = "SHA256CHECKSUMS.txt"
	maxArchiveSize     = 200 << 20
)

// SigningPolicy defines how a release repository's checksum file is verified.
type SigningPolicy int

const (
	// SigningRequired requires SHA256CHECKSUMS.txt.asc signed by the pinned GPG key.
	SigningRequired SigningPolicy = iota
	// SigningIfPresent always verifies SHA256CHECKSUMS.txt (and GitHub's sha256
	// asset digest when provided), and automatically enforces pinned GPG
	// verification whenever SHA256CHECKSUMS.txt.asc is present in the release.
	SigningIfPresent
)

// ReleaseSpec binds a Client to one GitHub release repository and verification policy.
type ReleaseSpec struct {
	Repository string
	Validator  validator.Kind
	// AcceptTag limits which published tags are offered. nil accepts all.
	AcceptTag          func(tag string) bool
	Signing            SigningPolicy
	SigningFingerprint string
	KeyURL             string
}

// SignedReleaseSpec returns the specification for signed v0.0.x releases.
func SignedReleaseSpec() ReleaseSpec {
	return ReleaseSpec{
		Repository:         SignedRepository,
		Validator:          validator.KindLegacy,
		Signing:            SigningRequired,
		SigningFingerprint: SigningFingerprint,
		KeyURL:             keyURL,
	}
}

// GoZenonReleaseSpec returns the specification for go-zenon releases. The same
// repository also publishes v0.0.x, which must never be offered here.
func GoZenonReleaseSpec() ReleaseSpec {
	return ReleaseSpec{
		Repository:         ReleaseRepository,
		Validator:          validator.KindGoZenon,
		AcceptTag:          validator.IsCurrentTag,
		Signing:            SigningIfPresent,
		SigningFingerprint: SigningFingerprint,
		KeyURL:             keyURL,
	}
}

type Asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type Release struct {
	Tag         string    `json:"tag_name"`
	Name        string    `json:"name"`
	PublishedAt time.Time `json:"published_at"`
	CreatedAt   time.Time `json:"created_at"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []Asset   `json:"assets"`
}

func (r Release) effectiveTime() time.Time {
	if !r.PublishedAt.IsZero() {
		return r.PublishedAt
	}
	return r.CreatedAt
}

// Client talks only to its fixed release repository. The token is never logged.
type Client struct {
	spec  ReleaseSpec
	http  *http.Client
	token string
}

// NewSignedClient constructs a client for the signed v0.0.x release repository.
func NewSignedClient(token string) *Client {
	return NewClientFor(SignedReleaseSpec(), token)
}

// NewReleaseClient constructs a client for go-zenon releases.
func NewReleaseClient(token string) *Client {
	return NewClientFor(GoZenonReleaseSpec(), token)
}

// NewClientFor constructs a client for an explicit ReleaseSpec.
func NewClientFor(spec ReleaseSpec, token string) *Client {
	return &Client{
		spec:  spec,
		token: token,
		http: &http.Client{
			Timeout: 10 * time.Minute,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return fmt.Errorf("too many download redirects")
				}
				if req.URL.Scheme != "https" {
					return fmt.Errorf("refusing non-HTTPS download redirect")
				}
				// Strip even for github.com subdomains: signed asset URLs need no token.
				req.Header.Del("Authorization")
				return nil
			},
		},
	}
}

// Spec returns the release specification bound to c.
func (c *Client) Spec() ReleaseSpec { return c.spec }

// Repository returns the owner/repo slug bound to c.
func (c *Client) Repository() string { return c.spec.Repository }

// KindFor returns the node implementation release installs. The version decides,
// so a go-zenon release is recognized in either release repository; other tags
// fall back to the repository's usual node.
func (c *Client) KindFor(release Release) validator.Kind {
	if validator.IsCurrentTag(release.Tag) {
		return validator.KindGoZenon
	}
	return c.spec.Validator
}

// List returns the non-draft releases c accepts in publication order, newest first.
func (c *Client) List(ctx context.Context) ([]Release, error) {
	slog.Info("Listing available releases from " + c.spec.Repository + "...")
	var releases []Release
	for page := 1; page <= 100; page++ {
		url := fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", c.spec.Repository, page)
		res, err := c.get(ctx, url, "application/vnd.github+json")
		if err != nil {
			return nil, err
		}
		var batch []Release
		err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&batch)
		_ = res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read releases: %w", err)
		}
		for _, r := range batch {
			if !r.Draft && r.Tag != "" && (c.spec.AcceptTag == nil || c.spec.AcceptTag(r.Tag)) {
				releases = append(releases, r)
			}
		}
		if len(batch) < 100 {
			sort.SliceStable(releases, func(i, j int) bool { return releases[i].effectiveTime().After(releases[j].effectiveTime()) })
			if len(releases) == 0 {
				return nil, fmt.Errorf("%w for %s in %s", ErrNoReleases, c.spec.Validator, c.spec.Repository)
			}
			return releases, nil
		}
	}
	return nil, fmt.Errorf("too many releases in %s", c.spec.Repository)
}

// Select defaults to the most recently published release when tag is empty.
func Select(releases []Release, tag string) (Release, error) {
	return SelectIn(releases, tag, SignedRepository)
}

// SelectIn selects tag from releases, reporting repo on not-found errors.
func SelectIn(releases []Release, tag, repo string) (Release, error) {
	if len(releases) == 0 {
		return Release{}, fmt.Errorf("no published releases available")
	}
	if tag == "" {
		return releases[0], nil
	}
	for _, r := range releases {
		if r.Tag == tag {
			return r, nil
		}
	}
	return Release{}, fmt.Errorf("published release %q not found in %s", tag, repo)
}

func (r Release) asset(name string) (Asset, error) {
	found, ok, err := r.findAsset(name)
	if err != nil {
		return Asset{}, err
	}
	if !ok {
		return Asset{}, fmt.Errorf("release %s is missing %s", r.Tag, name)
	}
	return found, nil
}

func (r Release) findAsset(name string) (Asset, bool, error) {
	var found Asset
	for _, a := range r.Assets {
		if a.Name != name {
			continue
		}
		if found.ID != 0 || a.ID <= 0 {
			return Asset{}, false, fmt.Errorf("invalid or duplicate asset %s in %s", name, r.Tag)
		}
		found = a
	}
	return found, found.ID != 0, nil
}

func (c *Client) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "nomctl")
	if req.URL.Host == "api.github.com" {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		if res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404 {
			return nil, fmt.Errorf("GitHub HTTP %d: check NOMCTL_GITHUB_TOKEN has Contents read access to %s (if private), and check API rate limits", res.StatusCode, c.spec.Repository)
		}
		return nil, fmt.Errorf("download failed: HTTP %d", res.StatusCode)
	}
	return res, nil
}

func (c *Client) download(ctx context.Context, url, path string, limit int64) error {
	res, err := c.get(ctx, url, "application/octet-stream")
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(res.Body, limit+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("%s exceeds download size limit", filepath.Base(path))
	}
	return closeErr
}
