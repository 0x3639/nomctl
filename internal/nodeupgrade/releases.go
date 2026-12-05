// Package nodeupgrade installs verified go-zenon and go-zenon-v1 releases and
// builds source upgrades with restore-point and storage-engine protection.
package nodeupgrade

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/0x3639/nomctl/internal/validator"
)

const (
	Repository         = validator.GoZenonReleaseRepo
	V1Repository       = validator.GoZenonV1ReleaseRepo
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
	Repository         string
	Validator          validator.Kind
	Signing            SigningPolicy
	SigningFingerprint string
	KeyURL             string
}

// GoZenonReleaseSpec returns the specification for signed go-zenon releases.
func GoZenonReleaseSpec() ReleaseSpec {
	return ReleaseSpec{
		Repository:         Repository,
		Validator:          validator.KindGoZenon,
		Signing:            SigningRequired,
		SigningFingerprint: SigningFingerprint,
		KeyURL:             keyURL,
	}
}

// GoZenonV1ReleaseSpec returns the specification for go-zenon-v1 beta releases.
// An empty repo defaults to 0x3639/go-zenon-v1.
func GoZenonV1ReleaseSpec(repo string) (ReleaseSpec, error) {
	normalized, err := NormalizeRepo(repo, V1Repository)
	if err != nil {
		return ReleaseSpec{}, err
	}
	return ReleaseSpec{
		Repository:         normalized,
		Validator:          validator.KindGoZenonV1,
		Signing:            SigningIfPresent,
		SigningFingerprint: SigningFingerprint,
		KeyURL:             keyURL,
	}, nil
}

var reGHPart = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// NormalizeRepo validates an owner/repo slug or GitHub URL, falling back to
// defaultRepo when input is empty.
func NormalizeRepo(input, defaultRepo string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		s = defaultRepo
	}
	if strings.ContainsAny(s, " \t\r\n?#") {
		return "", fmt.Errorf("invalid GitHub repository %q", input)
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("invalid GitHub repository %q: %w", input, err)
		}
		if (u.Scheme != "https" && u.Scheme != "http") || !strings.EqualFold(u.Host, "github.com") {
			return "", fmt.Errorf("release repository must live on github.com (got %q)", input)
		}
		s = strings.TrimPrefix(u.Path, "/")
	} else if strings.HasPrefix(strings.ToLower(s), "github.com/") {
		s = s[len("github.com/"):]
	}
	s = strings.TrimSuffix(strings.Trim(s, "/"), ".git")
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid GitHub repository %q: expected owner/repo", input)
	}
	for _, part := range parts {
		if !reGHPart.MatchString(part) || part == "." || part == ".." || strings.Contains(part, "..") {
			return "", fmt.Errorf("invalid GitHub repository %q", input)
		}
	}
	return parts[0] + "/" + parts[1], nil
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

// NewClient constructs a client for the signed go-zenon release repository.
func NewClient(token string) *Client {
	return NewClientFor(GoZenonReleaseSpec(), token)
}

// NewV1Client constructs a client for go-zenon-v1 releases (defaulting to
// 0x3639/go-zenon-v1 when repo is empty).
func NewV1Client(repo, token string) (*Client, error) {
	spec, err := GoZenonV1ReleaseSpec(repo)
	if err != nil {
		return nil, err
	}
	return NewClientFor(spec, token), nil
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

// List returns all non-draft releases in publication order, newest first.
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
			if !r.Draft && r.Tag != "" {
				releases = append(releases, r)
			}
		}
		if len(batch) < 100 {
			sort.SliceStable(releases, func(i, j int) bool { return releases[i].effectiveTime().After(releases[j].effectiveTime()) })
			if len(releases) == 0 {
				return nil, fmt.Errorf("no published releases found in %s", c.spec.Repository)
			}
			return releases, nil
		}
	}
	return nil, fmt.Errorf("too many releases in %s", c.spec.Repository)
}

// Select defaults to the most recently published release when tag is empty.
func Select(releases []Release, tag string) (Release, error) {
	return SelectIn(releases, tag, Repository)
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
