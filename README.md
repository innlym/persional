# Personal Page

本仓库同时包含 Next.js 前端、Go 后端和 AWS 发布配置。

## 目录

```text
front/                 Next.js 应用和 Lambda 打包逻辑
backend/               Go API、数据库迁移和 Fargate 镜像
infra/                 AWS SAM/CloudFormation 基础设施
infra/parameters/      各环境参数示例
scripts/               整体发布入口
```

## AWS 架构

详细设计见 [Dev 环境架构](docs/dev-architecture.md)。

```text
Browser
  -> Lambda Function URL
  -> Next.js Lambda (VPC)
  -> internal ALB
  -> ECS Service on Fargate
  -> SNS/SQS blue/green lanes (各自失败三次 -> DLQ)
  -> ECS 异步消费者 -> GitHub API
  -> PostgreSQL
```

ECS Service 还会注册为 Cloud Map 私有名称：
`api.<environment>.personal-page.internal`。前端固定通过 ALB 访问后端；Cloud Map
用于未来获得网络权限的 VPC 内部服务，不与 ALB 混用。

基础设施复用已有 VPC、私有子网和启用了 IAM 数据库认证的 PostgreSQL。模板不会创建 NAT Gateway 或数据库，
以免意外产生高成本资源。Fargate 需要访问 GitHub、SNS、SQS 并拉取 ECR 镜像，因此传入的
私有子网必须具有 NAT 出站能力，或者配置了所需的 VPC Endpoint；ALB 要求至少两个不同
可用区的子网。

## 本地开发

前端：

```bash
npm --prefix front ci
npm --prefix front run dev
```

后端和本地 PostgreSQL：

```bash
cd backend
docker compose up -d postgres
cp .env.example .env
# 编辑 .env，填写仅供本地开发使用的 GITHUB_ACCESS_TOKEN
go run .
```

运行检查（安装了 `make` 时也可以执行 `make test`）：

```bash
npm --prefix front run lint
(cd backend && go test ./...)
```

## 发布

GitHub Actions OIDC、发布角色和 Environment 的配置步骤见
[GitHub Actions 发布说明](docs/github-actions-deploy.md)。推送到 `master` 会自动发布 `dev`，
`prod` 从 Actions 页手工触发并经过 Environment 审批。

需要从本地发布时，完整前置条件和参数说明见 [infra/README.md](infra/README.md)。配置环境变量后执行：

```bash
./scripts/deploy.sh
```

发布脚本会依次创建或更新 ECR、构建并推送后端镜像、生成前端 Lambda ZIP 目录，最后
部署 Lambda、internal ALB、ECS Fargate、SNS/SQS 双消息通道、死信队列和 Cloud Map。后端更新使用
ECS Canary，先向新版本切少量流量，观察期内出现目标组 5xx 会自动回滚。ECS Task Role 使用 `rds-db:connect`
动态认证 PostgreSQL，并在运行时读取 SSM SecureString 中的 GitHub Token；Lambda 不接触该 Token。

dev 环境可以完整停机并按需恢复：

```bash
./scripts/stop-dev.sh
./scripts/start-dev.sh
```

停机脚本删除 dev 应用栈和 NAT Gateway、释放 NAT 的 Elastic IP，并临时停止 RDS；共享 ECR、
数据库存储和 VPC 会保留。恢复脚本重建 NAT、恢复私有子网路由、启动数据库，然后调用
`scripts/deploy.sh` 重新部署应用。RDS 最多连续停止七天，之后 AWS 会自动启动。
