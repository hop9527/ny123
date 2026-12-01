package release

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var Version = "dev"

const Repository = "hop9527/ny123"
const Branch = "main"

// These URLs identify defaults saved by existing installations.
const LegacyDownloadBase = "https://github.com/hajidishu/nekopass/releases/download"
const LegacyInstallerURL = "https://github.com/hajidishu/nekopass/releases/latest/download/install-agent.sh"

var tag = regexp.MustCompile(`^v([0-9]{1,8})\.([0-9]{1,8})\.([0-9]{1,8})$`)
var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func ValidCommit(v string) bool  { return commitID.MatchString(v) }
func ValidVersion(v string) bool { return ValidCommit(v) || tag.MatchString(v) }
func Newer(target, current string) bool {
	// Source installations compare the trusted branch head to the built commit.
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
}
type Client struct {
	HTTP *http.Client
	API  string
}

func NewClient() *Client {
	return &Client{HTTP: &http.Client{Timeout: 15 * time.Second}, API: "https://api.github.com/repos/" + Repository + "/branches/" + Branch}
}
func (c *Client) Latest(ctx context.Context) (Info, error) {
	var out Info
	r, err := http.NewRequestWithContext(ctx, "GET", c.API, nil)
	if err != nil {
		return out, errors.New("GitHub 更新地址无效")
	}
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("User-Agent", "Nekopass/"+Version)
	response, err := c.HTTP.Do(r)
	if err != nil {
		return out, errors.New("无法连接 GitHub，请稍后重试")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return out, errors.New("无法获取 GitHub main 分支，仓库不可访问或 API 请求受限")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return out, errors.New("GitHub 版本响应无效")
	}
	var raw struct {
		Name   string `json:"name"`
		Commit struct {
			SHA    string `json:"sha"`
			Commit struct {
				Committer struct {
					Date string `json:"date"`
				} `json:"committer"`
			} `json:"commit"`
		} `json:"commit"`
	}
	if json.Unmarshal(data, &raw) != nil || raw.Name != Branch || !ValidCommit(raw.Commit.SHA) {
		return out, errors.New("GitHub main 分支返回了无效的提交")
	}
	out = Info{Version: raw.Commit.SHA, URL: "https://github.com/" + Repository + "/commit/" + raw.Commit.SHA, PublishedAt: strings.TrimSpace(raw.Commit.Commit.Committer.Date)}
	return out, nil
}
