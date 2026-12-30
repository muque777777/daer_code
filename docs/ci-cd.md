# 服务端 CI/CD 方案

本文在 [三环境 Docker 部署方案](deployment.md) 之上增加 GitHub Actions。只发布服务端镜像，不构建 `web-client`，也不在服务器上编译源码。

## 1. 分支与发布规则

```mermaid
flowchart LR
  A[推送 testing] --> B[Go test / vet]
  B --> C[构建 sha-完整SHA 镜像]
  C --> D[按 digest 部署测试服]
  D --> E[健康检查通过]
  E --> F[标记 tested-完整SHA]
  G[合并 main] --> H[只运行测试 不自动部署]
  F --> I[在 main 手动触发 Server Release]
  H --> I
  I --> J[核对 main 祖先 测试标记和 digest]
  J --> K[production 人工审批]
  K --> L[同一 digest 逐台滚动部署]
```

- `dev`：日常开发分支，推送只运行测试，不构建镜像、不部署。
- `testing`：测试环境分支，每次推送自动执行测试、构建、推送镜像和测试服部署。部署失败不会添加测试通过标记。
- `main`：推送和 Pull Request 只运行测试。合并 `main` 不代表同意正式发布。
- 正式环境：在 `main` 的 Actions 页面手动运行 **Server Release**，输入已经进入 `main`、且在测试服完成验证的完整 40 位 commit SHA。GitHub Environment `production` 审批后才连接正式主机。
- 回滚：再次运行 **Server Release**，输入上一个可用且带测试标记的完整 SHA。回滚同样审批、同样逐台发布，不重新构建。

镜像使用两个标签：`sha-<SHA>` 是构建产物，`tested-<SHA>` 只在测试服部署和健康检查成功后指向同一镜像。正式工作流会比较两者的仓库 digest，并始终用 `仓库@sha256:...` 部署，因此审批后无法因标签变化而换包。`tested` 标记证明自动部署和健康检查通过；登录、建房、行牌、结算、重连和语音回调仍需在正式审批前人工验收。

## 2. 一次性 GitHub 配置

仓库使用私有镜像仓库，例如腾讯云 TCR：`ccr.ccs.tencentyun.com/<命名空间>/daer-server`。

### 仓库级配置

在 **Settings → Secrets and variables → Actions** 配置：

| 类型 | 名称 | 内容 |
|---|---|---|
| Variable | `DAER_IMAGE_REPOSITORY` | 不带标签的完整镜像仓库地址，第一段必须是仓库域名 |
| Secret | `TCR_USERNAME` | 私有镜像仓库只读/推送账号；CI 构建和测试标记需要推送权限 |
| Secret | `TCR_PASSWORD` | 上述账号密码或访问令牌 |

生产服务器上的 Docker 也必须能拉取该私有仓库。首次初始化服务器时使用独立的只读仓库账号执行 `docker login <仓库域名>`，不要把账号写入 `.deploy/*.env`。

### test Environment

创建 **Settings → Environments → test**，不配置人工审批，部署分支只允许 `testing`：

| 类型 | 名称 | 内容 |
|---|---|---|
| Secret | `DEPLOY_SSH_USER` | 测试服专用发布用户 |
| Secret | `DEPLOY_HOSTS` | 测试服主机名或 IP；多台时用逗号分隔 |
| Secret | `DEPLOY_SSH_KEY` | 发布用户的完整 OpenSSH 私钥，建议 ed25519 |
| Secret | `DEPLOY_KNOWN_HOSTS` | 从可信终端或云控制台核对后取得的服务器 host key 记录 |
| Variable | `DEPLOY_SSH_PORT` | SSH 端口；留空时脚本使用 22 |
| Variable | `DEPLOY_PATH` | 发布目录；留空时使用 `/opt/daer` |

### production Environment

创建 `production`，部署分支只允许 `main`，启用 **Required reviewers**。审批人应能确认测试验收结果。Secret/Variable 名称与 `test` 相同，但值全部使用正式环境的独立账号、密钥和主机列表，不能复用测试服私钥。

`DEPLOY_HOSTS` 的顺序就是发布顺序。按 `meta/gateway` 主机 → `room` 主机 → `admin` 主机排列，每台完成健康检查后才发布下一台。若 admin 与其他角色同机，该主机的角色会一起更新。

建议只允许仓库管理员修改 Environments、Actions 变量和 self-hosted runner 注册信息。私有镜像仓库权限应限制为指定仓库，禁止使用云账号主密钥。

## 3. 一次性服务器与 Runner 配置

在 VPC 内准备一台专用 Linux self-hosted runner，注册标签 `daer-deploy`。它通过私网 SSH 连接测试/正式主机，服务器安全组只需允许该 runner 的私网地址访问 SSH，不需要向 GitHub 公网开放 SSH。runner 不运行 Pull Request 的部署任务；不要把它注册到公开仓库。

每台目标服务器先按 [deployment.md](deployment.md) 安装 Docker、登录私有镜像仓库。首次把仓库中的 `deploy/` 和 `scripts/deploy-docker.sh` 人工复制到发布目录，再初始化真实配置：

```bash
sudo mkdir -p /opt/daer
# 给专用发布用户授予该目录权限，并完成 Docker 权限配置
cd /opt/daer
./scripts/deploy-docker.sh init test   # 正式主机改为 prod
# 编辑 .deploy/test.env / prod.env，填入独立密钥和角色配置
chmod 600 .deploy/*.env
```

之后 CI 只更新这两部分，不同步 Go 源码，也绝不覆盖 `.deploy/`。

`DEPLOY_KNOWN_HOSTS` 必须预先保存并固定。工作流不会运行 `ssh-keyscan`，也不会关闭 `StrictHostKeyChecking`；服务器重装或更换 host key 后，应先通过云控制台核验新指纹，再人工更新对应 Environment Secret。

发布用户需要读取发布目录、执行 Docker Compose 和拉取镜像的权限。正式每台主机的 `.deploy/prod.env` 继续通过 `DAER_SERVICES` 选择角色，节点 ID 不得重复。

## 4. 日常操作

测试发布只需正常推送 `testing`：

```bash
git push origin testing
```

在 **Server CI** 中依次检查 `Go test and vet`、`Build immutable image`、`Deploy test server`。最后一步出现 `测试部署及健康检查通过` 后，才可在测试服验收该版本。

正式发布：

1. 将已通过测试验收的 commit 合并到 `main`。
2. 在 `main` 分支打开 **Actions → Server Release → Run workflow**。
3. 输入完整 SHA，可用 `git rev-parse <待发布commit>` 获取，不能使用分支名、短 SHA 或 `latest`。
4. 工作流先确认 commit 已进入 `main`，再确认 `sha-<SHA>` 与 `tested-<SHA>` 的 digest 相同。任一条件不满足都会停止，不进入部署。
5. 审批人核对 commit、测试验收和数据库兼容性后，在 `production` 审批。审批通过后逐台更新，无需再次选择镜像。

回滚使用上一版本的完整 SHA 重复上述过程。当前服务启动可能自动补充数据库结构，镜像回滚不会撤销数据库变更；若新旧结构不兼容，应停止普通回滚，按备份或前向修复预案处理。

测试和正式部署均按 Environment 串行，不取消正在执行的发布。较晚完成的旧测试构建会在部署前检查 `testing` 最新 commit，发现已有新版本就跳过，避免覆盖新测试版本。某台主机失败会停止后续主机，已更新主机保持当前状态；先在 Actions 日志定位失败节点，再用相同审批流程修复或回滚。CI 不执行 `down -v`、数据库清理或整组容器停止。

## 5. 本地验证

修改工作流或发布脚本后，至少运行：

```bash
bash -n scripts/deploy-docker.sh scripts/ci-deploy.sh
go test ./...
go vet ./...
./scripts/deploy-docker.sh test check
./scripts/deploy-docker.sh prod check
```

最后两条要求对应 `.deploy` 配置已经填写。CI 的远端健康检查只证明容器和进程可用，不能替代业务验收、CLB 检查、备份恢复演练和数据库兼容性评审。
