package release

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

var Version = "dev"

const ManifestURL = "https://ny333.fluxapi.pro/version.json"

// These URLs identify defaults saved by existing installations.
const LegacyDownloadBase = "https://github.com/hajidishu/nekopass/releases/download"
const LegacyInstallerURL = "https://github.com/hajidishu/nekopass/releases/latest/download/install-agent.sh"

var tag = regexp.MustCompile(`^v([0-9]{1,8})\.([0-9]{1,8})\.([0-9]{1,8})$`)
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func ValidCommit(v string) bool  { return commitID.MatchString(v) }
func ValidVersion(v string) bool { return ValidCommit(v) || tag.MatchString(v) }
func Newer(target, current string) bool {
	// Source installations compare the published commit to the built commit.
	// The deployment script separately requires a fast-forward before installation.
	if ValidCommit(target) {
		return current != target
	}
	if ValidCommit(current) {
		return false
	}
	a, b := tag.FindStringSubmatch(target), tag.FindStringSubmatch(current)
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

type Info struct {
	Version     string `json:"version"`
	URL         string `json:"url"`
	PublishedAt string `json:"published_at"`
	// ProtocolVersion is the capability version the published build advertises.
	// It is optional: manifests written before it existed carry no such field.
	ProtocolVersion int32 `json:"protocol_version,omitempty"`
}
type Client struct {
	HTTP *http.Client
	URL  string
}

func NewClient() *Client {
	return &Client{URL: ManifestURL, HTTP: &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}
func (c *Client) Latest(ctx context.Context) (Info, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return Info{}, errors.New("站点版本文件地址无效")
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Cache-Control", "no-cache")
	r.Header.Set("User-Agent", "Nekopass/"+Version)
	response, err := c.HTTP.Do(r)
	if err != nil {
		return Info{}, errors.New("无法连接更新站点，请稍后重试")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Info{}, errors.New("无法读取更新站点的 version.json，请确认版本文件已发布")
	}
	const maxSize = 4096
	data, err := io.ReadAll(io.LimitReader(response.Body, maxSize+1))
	if err != nil || len(data) > maxSize {
		return Info{}, errors.New("站点版本文件读取失败或过大")
	}
	var raw struct {
		Version         string `json:"version"`
		PublishedAt     string `json:"published_at"`
		ProtocolVersion *int32 `json:"protocol_version"`
	}
	if json.Unmarshal(data, &raw) != nil || !ValidCommit(raw.Version) {
		return Info{}, errors.New("站点版本文件格式或提交号无效")
	}
	if raw.PublishedAt != "" {
		if _, err := time.Parse(time.RFC3339, raw.PublishedAt); err != nil {
			return Info{}, errors.New("站点版本文件中的发布时间无效")
		}
	}
	info := Info{Version: raw.Version, URL: c.URL, PublishedAt: raw.PublishedAt}
	if raw.ProtocolVersion != nil {
		if *raw.ProtocolVersion < 1 {
			return Info{}, errors.New("站点版本文件中的协议版本无效")
		}
		info.ProtocolVersion = *raw.ProtocolVersion
	}
	return info, nil
}
