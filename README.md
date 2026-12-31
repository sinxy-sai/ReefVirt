<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/ReefVirt-Dark.svg">
    <img src="assets/ReefVirt-Light.svg" width="132" alt="ReefVirt">
  </picture>
</p>

# ReefVirt

ReefVirt 是单台 Linux 计算节点的虚拟机管理服务。它通过私有 Unix 套接字接受 [ShoalStack](https://github.com/sinxy-sai/ShoalStack) 或 `reefctl` 的请求，为每台虚拟机启动一个 [MinnowVM](https://github.com/sinxy-sai/MinnowVM) 进程。管理服务、命令行与网络转发均使用 Go 标准库。

## 从命令行启动一台虚拟机

需要 Linux、Go 1.23 以上、Make、C++20 编译器。下例假定两个仓库位于同一父目录。本版需要 MinnowVM 0.3 及以上的控制通道。合并前请在 MinnowVM 检出 `feature/x86-and-data-disk`，在 ReefVirt 检出 `feature/fabric-and-ingress`。

```bash
make -C ../MinnowVM
make
mkdir -p state-images
cp ../MinnowVM/build/harbor.bin state-images/
bin/reefvirtd -vm ../MinnowVM/build/minnowvm -images state-images -state state
```

在同一目录打开第二个终端。

```bash
bin/reefctl define examples/domain.json
bin/reefctl start coral
bin/reefctl list
bin/reefctl send coral 'hello #'
bin/reefctl console coral
bin/reefctl pause coral
bin/reefctl resume coral
bin/reefctl stop coral
bin/reefctl snapshot coral
```

首次启动会收到 `hello 1`。再次启动后发送 `#` 应看到计数增加。关机后可运行 `bin/reefctl restore coral` 恢复快照。使用 `bin/reefctl -socket PATH list` 连接其他实例。

## 管理模型

| 模块 | 行为 |
| --- | --- |
| 定义 | [示例 JSON](examples/domain.json) 给出名称、ID、项目、网络、镜像、内存与磁盘。定义原子发布，服务重启后默认关机，可启用自动恢复 |
| 容量 | 默认 8 个运行槽位、1024 MiB RAM、4096 MiB 逻辑磁盘。通过 `-slots`、`-memory` 和 `-storage` 调整。暂停保留资源，关机释放内存和槽位 |
| 磁盘 | 每台实例有独立的稀疏 raw 数据盘，容量 1 至 1024 MiB。关机时可原子替换一份完整快照，快照按同等容量计入存储。请为临时复制保留物理磁盘空间 |
| 网络 | RV32 通过数据报端口接入，x86 使用带长度前缀的流。按项目与网络名隔离。默认仅限本节点，可启用多节点互联 |
| 控制台 | 保留本次启动的最近 64 KiB 输出。输入请求最多 1024 字节，队列满时拒绝写入。日志位于内存中，主机服务退出时清空 |
| 镜像 | `.bin` 为原始程序，`.linux` 传入 `console=ttyS0 rdinit=/bin/sh`。仅使用可信客机，镜像文件名区分大小写，禁止路径或符号链接 |

RV32 的 `start` 成功表示模拟器已加载镜像和设备并执行首批指令。客机完成引导后才会出现串口提示符。`pause` 与 `resume` 通过专用控制通道冻结和恢复客机时钟、CPU 和设备轮询。`stop` 与 `restart` 为强制操作，未落盘数据可能丢失。正常退出转为 `stopped`，模拟器出错转为 `error`。删除关机实例时一并删除数据盘及快照。停止管理服务会结束它的客机，保留磁盘和定义。

## HTTP v1

套接字默认为 `state/reef.sock`。文件系统权限就是授权边界，持有访问权的用户可管理该节点的所有项目。仅将它交给可信操作员和控制平面。

```bash
curl --unix-socket state/reef.sock http://reef/v1/host
curl --unix-socket state/reef.sock -X PUT --data-binary @state-images/harbor.bin \
  http://reef/v1/images/second.bin
```

| 方法和路径 | 语义 |
| --- | --- |
| `GET /v1/host` | 返回节点容量、镜像清单、域状态、CPU 时间与端口字节计数 |
| `PUT /v1/images/{name}` | 原始字节流，4 B 至 64 MiB，返回 SHA-256。禁止替换已有文件 |
| `POST /v1/domains` | 接受定义，分配数据盘，初始状态 `stopped` |
| `GET /v1/domains/{id}` | 域详情 |
| `POST /v1/domains/{id}/{action}` | `start`、`pause`、`resume`、`restart`、`stop`、`snapshot`、`restore`、`discard-snapshot` |
| `GET /v1/domains/{id}/console` | 返回 `{"text":"…"}` |
| `POST /v1/domains/{id}/console` | 发送 `{"text":"uname -a\r"}` |
| `DELETE /v1/domains/{id}` | 删除非运行实例 |

## 测试

```bash
make test
make integration MINNOW=../MinnowVM
```

`make test` 运行 Go 竞态检测与静态检查。`make integration` 额外启动三台真实客机，验证资源上限、暂停、恢复、重启、持久磁盘和跨项目网络隔离。需要允许创建 Unix 套接字的环境。

当前实现采用本项目的 HTTP 接口与 MinnowVM 驱动，未提供 libvirt ABI 或不可信多租户沙箱。RV32 磁盘和网络依赖客机支持 MinnowVM MMIO 协议。可用同一个专用 Linux 用户运行三层服务，无需 root。

[图标预览](ReefVirt-Preview.png) · [浅色和深色 SVG](assets) · [透明 PNG](png) · [带底色版本](backgrounds)

### 受管启动与磁盘保护

- `reefvirtd` 在子进程的文件描述符 4 上传递私有控制通道。RV32 启动最多等待 10 秒，暂停与继续各等待 3 秒。收到错误确认、超时或通道断开时会回收进程及网络端口。此时请查看 `reefctl console ID` 的本次启动日志。仅支持具备该握手的 [MinnowVM](https://github.com/sinxy-sai/MinnowVM/pull/3)。
- 创建快照前会验证源盘容量。恢复时先校验快照，再替换数据盘，因此可以用完好的快照修复截断或缺失的磁盘。对正在被 MinnowVM 独占的磁盘，快照、恢复与删除实例会返回冲突。
- 只需释放快照占用的容量时，先关机，再执行 `bin/reefctl discard-snapshot coral`。这会删除唯一的快照并立即释放存储配额，实例定义和当前数据盘保持原样。重复删除会返回 HTTP 409。

### x86 与独立云硬盘

给 reefvirtd 指定 `-qemu /usr/bin/qemu-system-x86_64 -accel auto`。按 MinnowVM 的 scripts/x86-images.sh 准备 debian.x86 和 debian.initrd 两个文件，缺少配对文件或后端时不发布 x86 镜像。定义中可传 `"cpus":2` 和 `"memoryMiB":256`。使用 QMP 协商、查询加速器并继续执行后才报告 running，客机系统稍后完成引导。可用 `TEST_QEMU=/绝对路径/qemu-system-x86_64 X86_IMAGES=/绝对路径/images make integration` 实测。

- POST /v1/volumes 接受 `{"id":"vol1","project":"demo","name":"data","diskMiB":16}`。
- POST /v1/volumes/vol1/attach 与 detach 接受 `{"instance":"vm1"}`，仅限同节点、同项目、已停机实例，每台一块附加盘。
- GET /v1/host 的 volumes 列出关联关系。DELETE /v1/volumes/vol1 仅删除已卸载的卷。卷单独计入存储，不随实例快照回滚。x86 双盘依次为 vda、vdb。

### 在线迁移和自动恢复

运行中的 x86 客机支持 QMP 预复制。两个节点的私有状态目录应为同一文件系统下的同级目录，例如 /srv/reef/node-a 和 /srv/reef/node-b，名称使用普通标识符。两端须使用兼容的 QEMU、相同的加速器及内容一致的镜像。需先卸载节点本地独立卷。仅在可信本机通过私有套接字调用。

```bash
curl --unix-socket /srv/reef/node-a/reef.sock -d '{"target":"/srv/reef/node-b/reef.sock"}' http://reef/v1/domains/pc/migrate
```

目标先以暂停状态接收 RAM 和设备状态，源端确认完成后退出。原子重命名整个实例目录转移磁盘、快照和启动策略，然后目标恢复执行。迁移过程中会阻塞两节点的管理操作。若在交接时收到错误，以实际持有实例目录的节点为准，检查实例状态后再启动。串口历史及已有网络连接不保证迁移。仅支持同机节点，无远程磁盘复制。

对 /v1/domains/{id}/enable-recovery 或 disable-recovery 发起 POST，可切换恢复策略（默认关闭）。启用后，异常退出使用 1、2、4、8 秒退避重试。重启代理时只拉起之前希望保持运行的实例。手动 stop 清除运行意图。该路径从磁盘重新启动，内存状态只在成功在线迁移时保留。

### 二层互联

默认网络只在本节点内有效。可选以下一种方式连接多个节点。代理根据虚拟机定义写入项目与网络标签。收到的远端帧只投递给匹配的本地端口，不再转发到其他节点。所有节点管理员都必须互相信任，拥塞时可能丢帧。没有内置 DHCP，测试镜像可在 eth0 配置同一子网内的不同地址。

- 同机节点可指定相同的 `-fabric /srv/reef/lan`，使用仅代理用户可访问的 0700 目录和 Unix 数据报。节点名单自动刷新。
- 不同宿主可用 `-mesh /etc/reef/mesh.json` 配置双向认证的 TLS 1.3 连接。各节点列出其他所有节点，使用同一个网络名称和专用 CA。每台机器持有自己的证书和私钥，证书需允许客户端和服务端认证，SAN 与对端访问地址一致。防火墙只对受信任节点放行监听端口。该通道只传输网络帧，管理接口仍为私有 Unix 套接字。

```json
{
  "name": "lab",
  "listen": "10.0.0.11:7431",
  "peers": ["10.0.0.12:7431"],
  "ca": "/etc/reef/ca.pem",
  "cert": "/etc/reef/node-a.pem",
  "key": "/etc/reef/node-a.key"
}
```

### x86 公网侧入站

可信控制器为实例配置单个宿主 IPv4 地址与端口白名单。QEMU 的隔离用户网络将允许的 TCP/UDP 端口转发至客机第二张网卡 10.0.2.15。默认没有监听端口。POST /v1/domains/{id}/ingress 接受以下请求，使用 `{"ingress":null}` 解绑。策略随定义保存，关机后停止转发，重启和迁移后重新应用。绑定失败时回滚已生效的端口。若控制通道丢失且无法确认回滚，则结束客机进程以关闭监听。

```json
{"ingress":{"ip":"127.0.0.2","group":"web","rules":[{"protocol":"tcp","port":18080,"guestPort":80}]}}
```

规则只控制弹性 IP 的新入站连接，不过滤同项目内网、已有连接和出站流量。请使用宿主实际拥有且专门预留的地址。仍需配置宿主防火墙。每组最多 16 条，宿主端口为 1024 至 65535，客机端口为 1 至 65535。

## x86 系统盘

使用新版 MinnowVM。节点启动参数示例 `-qemu qemu-system-x86_64 -memory 16384 -storage 204800 -uefi-code /usr/share/OVMF/OVMF_CODE_4M.fd -uefi-vars /usr/share/OVMF/OVMF_VARS_4M.fd`。上传可信独立的 .raw、.qcow2 或 .iso 文件（最大 64 GiB），按原 API 定义实例，支持 1–16 vCPU、128–16384 MiB 内存、最大 2 TiB 系统盘，受池容量限制。可传 `"uefi":true`。QCOW2 用 qemu-img 转换成独立稀疏 RAW，拒绝缩小和外部数据源。ISO 安装后停机 POST /v1/domains/{id}/eject。可选 seed 对象含 sshKey、userData、networkConfig，依赖 genisoimage。种子光盘含明文初始化数据，避免写入长期凭据。大镜像转换期间节点会串行等待，请预留时间及空间。

## 客机服务

`reefctl shutdown ID` 发送 ACPI 电源键，HTTP 202 表示已请求，请轮询状态。客机必须响应电源事件，超时不会自动强制关闭。原 stop、restart 仍会强制结束进程。

在新版 MinnowVM 上按需启用 `reefvirtd -guest-services`。新启动的 x86 实例可用 `reefctl display ID` 查询私有 VNC Unix 套接字，用支持 Unix 的 VNC 客户端连接，严禁公开转发。客机安装并启动 qemu-guest-agent 后可用 guest-ping、guest-os、guest-network。使用 POST /v1/domains/{id}/{操作名} 访问同一组命令。迁移两端使用相同的设备设置。

## 注册远程计算节点

保留本机 Unix 管理接口。为节点单独签发含节点 DNS SAN、serverAuth 和 clientAuth 的证书。管理面使用独立 CA，勿与二层 mesh 共用。启动参数 `-state /srv/reef/node1 -remote /etc/reef/remote.json`。

```json
{"name":"node1","listen":"10.0.0.1:9443","ca":"/etc/reef/ca.pem","cert":"/etc/reef/node.pem","key":"/etc/reef/node.key","clients":["controller","node2"],"peers":{"node2":"10.0.0.2:9443"}}
```

控制器按节点名验证服务器，节点仅允许已登记 DNS SAN 的管理客户端。未列入 peers 或 observers 的获准客户端拥有完整的主机管理权限，限可信管理网。节点名必须与状态目录末级相同。GET /v1/heartbeat 返回节点身份、协议版本及服务端时间，供控制器注册校验与存活探测。

## 跨主机在线迁移

两端以相同路径挂载支持跨主机文件锁和原子 rename 的共享 POSIX 文件系统，状态目录为同一目录下的 node1 与 node2。为两个节点配置相互信任的 remote.peers 和 clients。镜像内容、加速器和外设设置需一致，暂不支持附加数据盘。POST /v1/domains/{id}/migrate 传 `{"target":"peer:node2"}`。节点在 TLS 1.3 管理连接上升级独立的内存流，交接仍以目录原子改名为准。若返回所有权已移动的错误，先核实目标端。仅适用于能在超时时间内传完的小型虚拟机。

## 共享存储池

由管理员在所有节点的 /srv/reef 挂载同一 NFSv4 或内核 CephFS 文件系统，启用分布式锁。确认挂载后仅初始化一次 `printf 'fleet\n' > /srv/reef/.reef-pool`。启动时加 `-state /srv/reef/node1 -pool nfs -pool-id fleet`，CephFS 使用 cephfs。posix 模式只检查标记，适合本机测试。池类型和 ID 随节点清单返回，缺失挂载、错误池和跨池迁移均拒绝。存储额度按节点划分，实际分配受文件系统可用空间限制。需操作者分配配额、配置故障隔离及备份，不在代理中保管挂载密钥。附加卷仍由创建节点独占。

## 在线磁盘操作

x86 实例支持最多八块数据卷，按卷 ID 排序，客机应按文件系统 UUID 挂载。传统 attach/detach 仍限停机。运行时 POST /v1/volumes/{id}/hot-attach 或 hot-detach，正文 `{"instance":"vm1"}`，需要客机 PCI 热插拔支持，分离前请在客机卸载。未确认的卸载保留卷，停机后可重新处理。

运行中 x86 的 snapshot 通过 QMP 全量备份系统盘生成单个可恢复检查点，恢复需停机。另可指定 `-backups /private/export` 后执行 reefctl backup ID 生成带时间戳的独立 RAW 镜像，按系统盘重新导入。均为崩溃一致性，不含内存和数据盘。同步等待任务期间控制操作可能超时，先核对文件或实例状态，勿盲目重试。

## Linux 资源限制

按需使用 `-cgroup-root /sys/fs/cgroup/reef` 指定已委派并开启 cpu、memory、pids 控制器的 cgroup v2 子树。每次启动以 clone3 直接加入新组，按 vCPU 限 CPU 时间、按客机内存加 256 MiB 限制内存，禁止交换并限制任务数。启动失败或退出后清理空组。可另外指定 `-private-ns` 隔离 PID、IPC、UTS 和挂载命名空间，需系统授权。配置后缺少内核支持或权限会拒绝启动。仍共享文件系统内容、网络和服务账号，不能代替面向不可信镜像的完整沙箱。

### 异常资源与可观测性

启动时单个定义损坏会在 GET /v1/host 的 faults 中报告。健康实例仍可管理，修复原文件并重新加载前暂停新增分配和迁移。无法判定卷归属时额外暂停开机、删机及卷操作，保留文件供离线恢复。CPU 纳秒值来自 Linux 进程级累计用户态和内核态时间，包含 vCPU 线程，精度受系统时钟节拍限制。独立系统盘和已弹出 ISO 的实例可以在模板归档后启动；直接内核引导仍需源文件。迁移独立盘时两端须同时升级。

控制器在创建回执不明时可 POST /v1/reservations/{id}/cancel。只有确认定义不存在并持久化取消标记后才会返回 cancelled 和对应 ID。已取消的随机 ID 不得复用，勿清理 .cancelled 目录。

### 分离运行服务、维护和冷备份

可选择两个独立的服务运行。先用原启动参数加 -runtime 运行持有客机、网络和磁盘的长驻服务。再以同一私有状态目录运行 bin/reefvirtd -state /srv/reef/node1 -gateway。此时可单独重启接收本地请求的网关，运行服务继续监管客机。远程 TLS 和迁移仍由运行服务负责。普通单进程模式保持原有退出语义。勿同时运行两种模式。

用 reefctl drain 禁止新分配、启动和迁入，维护状态会持久化。逐台迁出或正常关机，确认 list 的 usedSlots 为 0 后才能停止运行服务，维护结束后执行 reefctl activate 并按需启动。运行服务意外退出仍属于冷恢复。构建后可设置 MINNOWVM 和 IMAGES 运行 scripts/gateway-test.sh 验证网关重启保持客机 PID。

节点冷备份需先停止所有写入者并确保文件系统健康。使用私有目录和唯一的新目标名。

```sh
bin/reef-archive save /srv/reef/node1 /backup/node1-v1
bin/reef-archive verify /backup/node1-v1
bin/reef-archive restore /backup/node1-v1 /restore/node1
```

备份会检查状态锁并复制系统盘、卷、检查点、配置、种子和 UEFI 变量，恢复时校验文件清单与 SHA-256 后才发布新目录。备份可能包含明文初始化信息，放入加密存储并限制访问。校验和用于发现数据损坏。请另行同步外部镜像、固件、控制面、密钥和存储池标记。预留全部逻辑容量。隔离原节点后再启动恢复副本，不要并行启动两个副本。

### 控制器任期和证书角色

多控制器集群建议启用 -require-epoch，搭配 ShoalStack 的 -etcd 和 -fence。每台代理在同一生命周期锁内持久化接受过的最高 etcd 修订号，低于该值的写请求被拒绝。目标端只接受与已登记任期一致的迁入。使用独立 etcd 集群时不要复用原有状态目录，恢复 etcd 前应确保修订号向前推进。此机制只约束已获知新任期的节点，失联节点须在存储或电源层可靠隔离后再接管。

remote 中 peers 对应的证书仅可访问迁移和心跳接口。可将 clients 中的其他只读身份加入 observers，仅允许读取节点清单及心跳。控制器应使用独立证书。运维工具 reefctl 可通过 -epoch 指定当前任期。

### IPv4 端口规则与受限运行模式

可选 -lan-policy /private/lan.json 加载按项目与网络配置的无状态规则。启用后只接受列出的 x86 网络，需由控制器提供私有 fixedIP。检查发出帧的 MAC、IPv4 来源与 ARP 声明，对进入网卡的 IPv4 检查目标地址。默认拒绝未匹配的流量、IPv4 分片和 IPv6。ARP 与 DHCP 有独立规则。每方向使用一秒固定窗口限速，0 表示不限。规则中的端口为目的端口，0 表示任意。需要按业务显式放行回程。不同宿主应部署相同配置。以下示例仅放行项目内 ping。

```json
{"default/lan":{"bytesPerSecond":10485760,"rules":[{"direction":"in","protocol":"icmp","peer":"10.0.0.0/24"},{"direction":"out","protocol":"icmp","peer":"10.0.0.0/24"}]}}
```

-jail 是另一个可选的受限配置。依赖 bwrap、用户命名空间、已委派 cgroup v2、上面的端口规则和支持 --sandbox 的 MinnowVM。为每台客机创建独立命名空间，挂入只读系统工具、指定镜像和该客机专用磁盘，运行 QEMU seccomp。状态与私有资料必须放在 /usr、/lib、/lib64 以外。仅用于已验证的受信任主机，先行验收设备可见性、特权边界与资源上限。此模式禁用宿主端口转发、图形与客机代理套接字、热挂载、在线备份和热迁移。普通模式的浮动 IP 需要独立过滤。尚未在受委派的生产宿主验收。

### 节点能力、分布式 DHCP 和镜像复制

-zone 指定可用区，-vcpus 指定运行实例的 vCPU 总上限。requireKVM 规格只在有权限打开 KVM 的 QEMU 节点上启动，强制使用 KVM。镜像可通过管理通道 GET /v1/images/{name} 流式读取。PUT 可传 X-Shoal-Image-SHA256 在发布前核验摘要。定义中的 imageSHA256 会在创建时核对，直接内核启动还会在引导前核对主镜像。

启用 -local-dhcp 后代理可在每台客机端口本地应答对应固定地址的 DHCP Discover 和 Request。实例定义需由控制器携带 fixedIP 和 lan 的 CIDR、Gateway、DNS。全网统一使用此模式时不需要通过 mesh 转发 DHCP 请求。请避免在同一网段同时运行多个地址分配服务。IPv4 网关和 DNS 服务仍需单独部署。

### 数据卷扩容、快照与交接

卸载后对 /v1/volumes/{id}/grow POST {"diskMiB":2048} 只扩不缩。先持久化目标大小，重新加载卷时完成中断的扩容。文件系统需在客机内另行扩展。snapshot 和 clone 接收新卷 id、name 及可选 diskMiB，制作完整副本。快照禁止直接挂载，从快照执行 clone 可生成新可写卷。

同一共享池内用 prepare 和 claim 交接已卸载卷。向源端 POST /v1/volumes/{id}/prepare，向目标端 POST /v1/volumes/{id}/claim，正文均为 {"source":"node1","target":"node2","project":"default","poolID":"fleet"}。源端锁定后拒绝其他操作，目标端使用独占文件锁和原子目录移动。重新读取两端清单确定归属。若目标未接收，可在仍持有卷的节点 POST cancel-move 和空 JSON 对象解除锁定。要求同一文件系统、稳定锁和一致节点名。生产 NFS 和 CephFS 须单独验证。

### 固定 x86 机型和迁移约束

使用同一版本的 ReefVirt 和 MinnowVM，按节点设置 -machine、-cpu-model、-numa-nodes、-pin-cpus、-disk-iops 和 -hugepages。NUMA 节点必须平分每台客机的内存和 vCPU。绑核集合供整个进程使用。巨页与 jail 不能组合。CPU 为 host 时只允许 KVM 并禁止热迁移。

迁移握手在传输内存前核对 QMP 返回的 QEMU 版本、机型、CPU 模型、NUMA 配置、固件摘要、磁盘限速与客机服务设置。混用旧版代理会拒绝迁移。两端可配置 -migration-timeout 2m，允许 20s 至 4m，默认 23s。网络、存储、物理 CPU 特性和 QEMU 构建选项仍需在部署时验证。

### 共享池预留与卷设备恢复

在 .reef-pool 旁统一放置 .reef-capacity.json，并在所有代理开启 -require-capacity。例如一个 100 GiB 的共享池可给两台节点各分配 45 GiB，预留 10 GiB。

```json
{"pool":"cluster","limitMiB":102400,"reserveMiB":10240,"nodes":{"node1":46080,"node2":46080}}
```

节点名为状态目录末级名称，-storage 不得高于对应预算。各分区之和加预留不得超过限制，限制不能超过挂载文件系统的总容量。代理拒绝清单变更后的常规管理操作。调整时先暂停所有分配并协调重启。该预算仅覆盖托管磁盘、卷与快照。外部备份、镜像和其他进程的写入需另设配额并监视实际剩余空间。

热挂载和卸载会先写 attachment.json。设备变更或元数据落盘无法确认时冻结卷变更与启动，待冷重启后按 volume.json 的提交结果重新构建设备。若日志与登记状态冲突，先人工核对磁盘归属。重启运行时前请先安排停机或迁出。

### 校验签名镜像清单

在可信发布机生成 UTF-8 JSON 文件 images.json，格式为 {"version":1,"images":{"os.raw":"完整的小写 SHA-256"}}。直启 pc.x86 时还要登记 pc.initrd。使用已有 Ed25519 发布密钥签署原始字节。

```sh
openssl pkeyutl -sign -rawin -inkey release.key -in images.json -out images.json.sig
openssl pkey -in release.key -pubout -out release.pub
```

仅分发清单、签名和可信公钥。代理增加 -catalog /etc/reef/images.json -catalog-key /etc/reef/release.pub 后，启动时验签，导入时比对摘要，创建实例及启动仍需外部介质的实例时核验文件，包括直接引导的初始内存盘。已转换的独立系统盘由实例自行修改。清单只控制初始来源，不能替代磁盘备份或客户机安全启动。保持镜像目录仅允许运维写入，轮换清单时保留现存实例引用的版本。

隔离模式下，制备 QCOW2 和 NoCloud 介质时，qemu-img 与 genisoimage 必须在 /usr/bin。制备进程同样进入独立命名空间及资源组，文件访问限制在运行库、临时制备目录与必要的单个输入镜像，并清空继承环境。请用独立的非特权运维账号运行代理，保持私有目录位于 /usr、/lib 和 /lib64 以外。

迁移握手还要求两端的客机网络过滤规则和带宽、DHCP 模式、命名空间、资源组、任期约束及签名清单一致。旧版迁移代理不会完成新握手，更新期间请在同版本节点间操作。
