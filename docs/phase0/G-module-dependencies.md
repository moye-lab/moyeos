# G. 模块依赖关系图

```mermaid
flowchart TB
  subgraph Desktop["1 Desktop Layer"]
    XFCE[XFCE + LightDM]
    Icons[桌面图标 / 启动器]
  end
  subgraph Apps["2 Application Layer（独立窗口进程）"]
    Center[MoyeOS Center]
    Mihomo[Mihomo Manager]
    DockerMgr[Docker Manager]
    AdGuard[AdGuard Manager]
    WG[WireGuard Manager]
    AppCenter[Application Center]
  end
  subgraph Mgmt["3 Management Layer"]
    API[Management API<br/>认证/授权/日志]
    Lifecycle[应用生命周期]
    CfgMgr[配置管理<br/>备份/校验/回滚]
  end
  subgraph Net["4 Network Layer"]
    Controller[Network Controller]
  end
  subgraph Svc["5 System Services"]
    Backend[网络后端<br/>NM 或 networkd]
    NFT[nftables]
    DNS[dnsmasq]
    Docker[Docker Engine]
    MihomoCore[Mihomo Core]
  end
  Kernel[6 Linux Kernel<br/>转发/路由/Netfilter]

  Icons --> Center & Mihomo & DockerMgr & AdGuard & WG & AppCenter
  Center --> API
  AppCenter --> Lifecycle
  Mihomo --> MihomoCore
  DockerMgr --> Docker
  API --> Controller
  API --> CfgMgr
  Controller --> Backend & NFT & DNS
  Backend --> Kernel
  NFT --> Kernel
  DNS --> Kernel
  XFCE -.不依赖.-> Controller
```

依赖规则：上层只经受控 API/IPC 调下层；应用 GUI 关闭不影响后台
服务；桌面层与 Network Controller 无依赖关系（桌面崩溃不影响转发）；
应用不得默认接管系统 DNS/防火墙/默认路由，须用户明确确认。
