// Package store 是应用商店目录（1.0.2）：系统能装的应用全收录并
// 明确分类。条目只有真实安装路径：bundle（自带包 SHA256 校验）、
// apt（Debian 仓库包）、docker（镜像模板）、binary（官方单二进制
// 钉版本+SHA256）。目录是白名单：netd 只按 id 查表执行固定 argv，
// 前端传什么都变不出任意命令。
package store

type Entry struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"` // bundle|apt|docker|binary
	Name     string   `json:"name"`
	Desc     string   `json:"desc"`
	Version  string   `json:"version"`
	Size     string   `json:"size"`
	Category string   `json:"category"`
	Icon     string   `json:"icon,omitempty"` // bundle 图标路径；其余前端字母头像
	Warning  string   `json:"warning,omitempty"`
	// apt
	Package string `json:"-"`
	// docker
	Image   string   `json:"-"`
	Ports   []string `json:"ports,omitempty"` // host:container
	Volumes []string `json:"-"`
	Env     []string `json:"-"`
	// binary
	URL       string `json:"-"`
	SHA256    string `json:"-"`
	Archive   string `json:"-"` // tar.gz|zip|raw
	InnerPath string `json:"-"` // 压缩包内二进制相对路径（raw 为空）
	Unit      string `json:"-"` // 可选 systemd unit 名（不自动启用）
}

const (
	CatNetwork = "网络与路由"
	CatSystem  = "系统与管理"
	CatDesktop = "Linux 桌面应用"
	CatDocker  = "Docker 应用"
	CatDev     = "开发工具"
	CatBinary  = "二进制应用"
)

var Catalog = []Entry{
	// 网络与路由（bundle）
	{ID: "moyeos-mihomo-manager", Kind: "bundle", Name: "Mihomo", Desc: "Mihomo 代理核心管理：订阅、节点、分组与连接", Version: "1.0.2", Size: "约 2 MB", Category: CatNetwork, Icon: "/usr/share/icons/hicolor/512x512/apps/moyeos-mihomo-manager.png"},
	{ID: "moyeos-adguard-manager", Kind: "bundle", Name: "AdGuard", Desc: "AdGuard Home DNS 去广告管理（默认不接管 53 端口）", Version: "1.0.2", Size: "约 2 MB", Category: CatNetwork, Icon: "/usr/share/icons/hicolor/512x512/apps/moyeos-adguard-manager.png"},
	{ID: "moyeos-wireguard-manager", Kind: "bundle", Name: "WireGuard", Desc: "WireGuard 隧道创建与启停（默认不改默认路由）", Version: "1.0.2", Size: "约 2 MB", Category: CatNetwork, Icon: "/usr/share/icons/hicolor/512x512/apps/moyeos-wireguard-manager.png"},
	// 系统与管理
	{ID: "moyeos-docker-manager", Kind: "bundle", Name: "Docker", Desc: "Docker 容器与镜像管理", Version: "1.0.2", Size: "约 2 MB", Category: CatSystem, Icon: "/usr/share/icons/hicolor/512x512/apps/moyeos-docker-manager.png", Warning: "Docker socket 权限等同 root"},
	{ID: "moyeos-center", Kind: "bundle", Name: "MoyeOS Center", Desc: "本地网络管理中心（系统预装组件）", Version: "1.0.2", Size: "预装", Category: CatSystem, Icon: "/usr/share/icons/hicolor/512x512/apps/moyeos-center.png"},
	{ID: "apt-htop", Kind: "apt", Name: "htop", Desc: "交互式进程与资源监视器", Version: "Debian 仓库", Size: "约 1 MB", Category: CatSystem, Package: "htop"},
	{ID: "apt-synaptic", Kind: "apt", Name: "Synaptic", Desc: "图形化软件包管理器", Version: "Debian 仓库", Size: "约 10 MB", Category: CatSystem, Package: "synaptic"},
	{ID: "apt-gparted", Kind: "apt", Name: "GParted", Desc: "图形化磁盘分区编辑器", Version: "Debian 仓库", Size: "约 15 MB", Category: CatSystem, Package: "gparted", Warning: "分区操作有数据丢失风险"},
	{ID: "apt-keepassxc", Kind: "apt", Name: "KeePassXC", Desc: "本地密码管理器", Version: "Debian 仓库", Size: "约 40 MB", Category: CatSystem, Package: "keepassxc"},
	// Linux 桌面应用（apt）
	{ID: "apt-firefox-esr", Kind: "apt", Name: "Firefox ESR", Desc: "Mozilla 网页浏览器（长期支持版）", Version: "Debian 仓库", Size: "约 90 MB", Category: CatDesktop, Package: "firefox-esr"},
	{ID: "apt-chromium", Kind: "apt", Name: "Chromium", Desc: "Chromium 开源浏览器", Version: "Debian 仓库", Size: "约 120 MB", Category: CatDesktop, Package: "chromium"},
	{ID: "apt-libreoffice", Kind: "apt", Name: "LibreOffice", Desc: "办公套件：文档、表格、演示", Version: "Debian 仓库", Size: "约 600 MB", Category: CatDesktop, Package: "libreoffice"},
	{ID: "apt-vlc", Kind: "apt", Name: "VLC", Desc: "全能媒体播放器", Version: "Debian 仓库", Size: "约 80 MB", Category: CatDesktop, Package: "vlc"},
	{ID: "apt-mpv", Kind: "apt", Name: "mpv", Desc: "轻量视频播放器", Version: "Debian 仓库", Size: "约 30 MB", Category: CatDesktop, Package: "mpv"},
	{ID: "apt-gimp", Kind: "apt", Name: "GIMP", Desc: "图像编辑", Version: "Debian 仓库", Size: "约 200 MB", Category: CatDesktop, Package: "gimp"},
	{ID: "apt-inkscape", Kind: "apt", Name: "Inkscape", Desc: "矢量图形编辑", Version: "Debian 仓库", Size: "约 150 MB", Category: CatDesktop, Package: "inkscape"},
	{ID: "apt-mousepad", Kind: "apt", Name: "Mousepad", Desc: "XFCE 文本编辑器", Version: "Debian 仓库", Size: "约 3 MB", Category: CatDesktop, Package: "mousepad"},
	{ID: "apt-file-roller", Kind: "apt", Name: "归档管理器", Desc: "压缩包图形化管理", Version: "Debian 仓库", Size: "约 5 MB", Category: CatDesktop, Package: "file-roller"},
	{ID: "apt-gnome-calculator", Kind: "apt", Name: "计算器", Desc: "GNOME 计算器", Version: "Debian 仓库", Size: "约 8 MB", Category: CatDesktop, Package: "gnome-calculator"},
	{ID: "apt-ristretto", Kind: "apt", Name: "Ristretto", Desc: "XFCE 图片查看器", Version: "Debian 仓库", Size: "约 3 MB", Category: CatDesktop, Package: "ristretto"},
	{ID: "apt-transmission", Kind: "apt", Name: "Transmission", Desc: "BitTorrent 下载客户端", Version: "Debian 仓库", Size: "约 15 MB", Category: CatDesktop, Package: "transmission-gtk"},
	{ID: "apt-audacity", Kind: "apt", Name: "Audacity", Desc: "音频录制与编辑", Version: "Debian 仓库", Size: "约 60 MB", Category: CatDesktop, Package: "audacity"},
	{ID: "apt-obs", Kind: "apt", Name: "OBS Studio", Desc: "录屏与直播推流", Version: "Debian 仓库", Size: "约 120 MB", Category: CatDesktop, Package: "obs-studio"},
	{ID: "apt-thunderbird", Kind: "apt", Name: "Thunderbird", Desc: "邮件客户端", Version: "Debian 仓库", Size: "约 90 MB", Category: CatDesktop, Package: "thunderbird"},
	{ID: "apt-flameshot", Kind: "apt", Name: "Flameshot", Desc: "截图与标注工具", Version: "Debian 仓库", Size: "约 10 MB", Category: CatDesktop, Package: "flameshot"},
	// 开发工具（apt）
	{ID: "apt-git", Kind: "apt", Name: "Git", Desc: "版本控制", Version: "Debian 仓库", Size: "约 20 MB", Category: CatDev, Package: "git"},
	{ID: "apt-vim", Kind: "apt", Name: "Vim", Desc: "终端编辑器", Version: "Debian 仓库", Size: "约 10 MB", Category: CatDev, Package: "vim"},
	{ID: "apt-neovim", Kind: "apt", Name: "Neovim", Desc: "现代终端编辑器", Version: "Debian 仓库", Size: "约 25 MB", Category: CatDev, Package: "neovim"},
	{ID: "apt-tmux", Kind: "apt", Name: "tmux", Desc: "终端复用器", Version: "Debian 仓库", Size: "约 2 MB", Category: CatDev, Package: "tmux"},
	{ID: "apt-build-essential", Kind: "apt", Name: "build-essential", Desc: "gcc/make 等编译工具链", Version: "Debian 仓库", Size: "约 200 MB", Category: CatDev, Package: "build-essential"},
	{ID: "apt-python3-pip", Kind: "apt", Name: "Python pip", Desc: "Python 包管理器", Version: "Debian 仓库", Size: "约 15 MB", Category: CatDev, Package: "python3-pip"},
	{ID: "apt-nodejs", Kind: "apt", Name: "Node.js", Desc: "JavaScript 运行时", Version: "Debian 仓库", Size: "约 80 MB", Category: CatDev, Package: "nodejs"},
	{ID: "apt-golang", Kind: "apt", Name: "Go", Desc: "Go 语言工具链", Version: "Debian 仓库", Size: "约 300 MB", Category: CatDev, Package: "golang"},
	{ID: "apt-sqlitebrowser", Kind: "apt", Name: "DB Browser for SQLite", Desc: "SQLite 数据库图形工具", Version: "Debian 仓库", Size: "约 20 MB", Category: CatDev, Package: "sqlitebrowser"},
	{ID: "apt-docker-compose", Kind: "apt", Name: "Docker Compose", Desc: "多容器编排工具", Version: "Debian 仓库", Size: "约 60 MB", Category: CatDev, Package: "docker-compose"},
	// Docker 应用（模板：一键部署，端口/卷默认，数据卷保留）
	{ID: "docker-nginx", Kind: "docker", Name: "Nginx", Desc: "Web 服务器", Version: "官方镜像", Size: "约 50 MB", Category: CatDocker, Image: "nginx:stable-alpine", Ports: []string{"8080:80"}, Volumes: []string{"moyeos-nginx-html:/usr/share/nginx/html"}},
	{ID: "docker-caddy", Kind: "docker", Name: "Caddy", Desc: "自动 HTTPS 的 Web 服务器", Version: "官方镜像", Size: "约 50 MB", Category: CatDocker, Image: "caddy:2-alpine", Ports: []string{"8081:80", "8443:443"}, Volumes: []string{"moyeos-caddy-data:/data"}},
	{ID: "docker-jellyfin", Kind: "docker", Name: "Jellyfin", Desc: "家庭媒体服务器", Version: "官方镜像", Size: "约 400 MB", Category: CatDocker, Image: "jellyfin/jellyfin:latest", Ports: []string{"8096:8096"}, Volumes: []string{"moyeos-jellyfin-config:/config", "moyeos-jellyfin-cache:/cache"}},
	{ID: "docker-nextcloud", Kind: "docker", Name: "Nextcloud", Desc: "私有云盘与协作", Version: "官方镜像", Size: "约 500 MB", Category: CatDocker, Image: "nextcloud:stable-apache", Ports: []string{"8082:80"}, Volumes: []string{"moyeos-nextcloud:/var/www/html"}},
	{ID: "docker-gitea", Kind: "docker", Name: "Gitea", Desc: "自托管 Git 服务", Version: "官方镜像", Size: "约 200 MB", Category: CatDocker, Image: "gitea/gitea:latest", Ports: []string{"3000:3000", "2222:22"}, Volumes: []string{"moyeos-gitea:/data"}},
	{ID: "docker-portainer", Kind: "docker", Name: "Portainer", Desc: "Docker 图形化管理", Version: "官方镜像", Size: "约 150 MB", Category: CatDocker, Image: "portainer/portainer-ce:latest", Ports: []string{"9000:9000"}, Volumes: []string{"moyeos-portainer:/data", "/var/run/docker.sock:/var/run/docker.sock"}, Warning: "挂载 Docker socket，权限等同 root"},
	{ID: "docker-uptime-kuma", Kind: "docker", Name: "Uptime Kuma", Desc: "服务可用性监控", Version: "官方镜像", Size: "约 200 MB", Category: CatDocker, Image: "louislam/uptime-kuma:1", Ports: []string{"3001:3001"}, Volumes: []string{"moyeos-kuma:/app/data"}},
	{ID: "docker-vaultwarden", Kind: "docker", Name: "Vaultwarden", Desc: "Bitwarden 兼容密码库服务", Version: "官方镜像", Size: "约 100 MB", Category: CatDocker, Image: "vaultwarden/server:latest", Ports: []string{"8083:80"}, Volumes: []string{"moyeos-vaultwarden:/data"}},
	{ID: "docker-home-assistant", Kind: "docker", Name: "Home Assistant", Desc: "智能家居中枢", Version: "官方镜像", Size: "约 600 MB", Category: CatDocker, Image: "ghcr.io/home-assistant/home-assistant:stable", Ports: []string{"8123:8123"}, Volumes: []string{"moyeos-homeassistant:/config"}},
	{ID: "docker-qbittorrent", Kind: "docker", Name: "qBittorrent", Desc: "BT 下载（Web UI）", Version: "linuxserver 镜像", Size: "约 150 MB", Category: CatDocker, Image: "lscr.io/linuxserver/qbittorrent:latest", Ports: []string{"8084:8080"}, Volumes: []string{"moyeos-qbittorrent:/config", "moyeos-downloads:/downloads"}, Env: []string{"WEBUI_PORT=8080"}},
	{ID: "docker-syncthing", Kind: "docker", Name: "Syncthing", Desc: "设备间文件同步", Version: "官方镜像", Size: "约 80 MB", Category: CatDocker, Image: "syncthing/syncthing:latest", Ports: []string{"8384:8384"}, Volumes: []string{"moyeos-syncthing:/var/syncthing"}},
	{ID: "docker-adguardhome", Kind: "docker", Name: "AdGuard Home (Docker)", Desc: "DNS 去广告（容器版，与 Manager 二选一）", Version: "官方镜像", Size: "约 80 MB", Category: CatDocker, Image: "adguard/adguardhome:latest", Ports: []string{"3002:3000", "5353:53/udp"}, Volumes: []string{"moyeos-adguardhome-work:/opt/adguardhome/work", "moyeos-adguardhome-conf:/opt/adguardhome/conf"}, Warning: "DNS 端口默认映射 5353，避免与系统 DNS 冲突"},
	{ID: "docker-hello", Kind: "docker", Name: "hello-world", Desc: "Docker 冒烟测试镜像（跑完即退）", Version: "官方镜像", Size: "约 20 KB", Category: CatDocker, Image: "hello-world:latest"},
	// 二进制应用（官方单二进制，钉版本 + SHA256，装到 /usr/local/lib/moyeos/bin）
	{ID: "bin-rclone", Kind: "binary", Name: "rclone", Desc: "云存储同步命令行工具", Version: "v1.68.2", Size: "约 25 MB", Category: CatBinary, URL: "https://github.com/rclone/rclone/releases/download/v1.68.2/rclone-v1.68.2-linux-amd64.zip", SHA256: "0e6fa18051e67fc600d803a2dcb10ddedb092247fc6eee61be97f64ec080a13c", Archive: "zip", InnerPath: "rclone-v1.68.2-linux-amd64/rclone"},
	{ID: "bin-cloudflared", Kind: "binary", Name: "cloudflared", Desc: "Cloudflare Tunnel 客户端", Version: "2024.12.2", Size: "约 40 MB", Category: CatBinary, URL: "https://github.com/cloudflare/cloudflared/releases/download/2024.12.2/cloudflared-linux-amd64", SHA256: "5237675a5e806120729acc78c5be02f9db5f406717699587abfa72b49b39fe40", Archive: "raw"},
	{ID: "bin-frpc", Kind: "binary", Name: "frpc", Desc: "frp 内网穿透客户端", Version: "v0.61.1", Size: "约 15 MB", Category: CatBinary, URL: "https://github.com/fatedier/frp/releases/download/v0.61.1/frp_0.61.1_linux_amd64.tar.gz", SHA256: "bff260b68ca7b1461182a46c4f34e9709ba32764eed30a15dd94ac97f50a2c40", Archive: "tar.gz", InnerPath: "frp_0.61.1_linux_amd64/frpc"},
	{ID: "bin-syncthing", Kind: "binary", Name: "Syncthing (二进制)", Desc: "文件同步单二进制版", Version: "v1.29.2", Size: "约 30 MB", Category: CatBinary, URL: "https://github.com/syncthing/syncthing/releases/download/v1.29.2/syncthing-linux-amd64-v1.29.2.tar.gz", SHA256: "8413aa2929ff00f50fe94e396f4eb2568e9e615b8e8bdabad662051bc871fe4e", Archive: "tar.gz", InnerPath: "syncthing-linux-amd64-v1.29.2/syncthing"},
}

func ByID(id string) (Entry, bool) {
	for _, e := range Catalog {
		if e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

func Categories() []string {
	return []string{CatNetwork, CatSystem, CatDesktop, CatDocker, CatDev, CatBinary}
}
