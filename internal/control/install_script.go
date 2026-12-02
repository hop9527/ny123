package control

import (
	"net/http"

	"github.com/nekopass/nekopass/internal/release"
)

// installScript serves the node installer behind the short command
//
//	bash <(curl -fsSL 'https://panel/install.sh') -t TOKEN -u 'https://panel'
//
// by redirecting to the installer built with this panel's commit, so a copied
// command always installs the Agent the panel runs.
func installScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !release.ValidCommit(release.Version) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("此面板未提供节点安装脚本，请从 hop9527/ny123 源码部署面板。\n"))
		return
	}
	http.Redirect(w, r, "/downloads/ny123/"+release.Version+"/install-agent.sh", http.StatusFound)
}
