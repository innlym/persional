# Dev 环境架构

本文描述 `dev` 环境在 `ap-southeast-1` 的目标架构、网络边界、认证方式和发布流程。
基础设施入口为 `infra/template.yaml`，发布入口为 `scripts/deploy.sh`。

## 总体架构

浏览器只访问 Next.js Lambda 暴露的 Function URL。Next.js 同时承担页面服务和 BFF，
通过 internal ALB 调用运行在 ECS Fargate 上的 Go API。Go API 使用 ECS Task Role 动态生成
RDS IAM Token，并通过 TLS 连接 PostgreSQL。查询请求先持久化，再经 SNS 按版本通道投递到
blue/green SNS/SQS 通道；对应 ECS Revision 中的消费者异步调用 GitHub，连续失败三次的消息进入各自死信队列。

```mermaid
flowchart TB
    Browser["浏览器"]
    GitHub["GitHub API"]

    subgraph AWS["AWS · ap-southeast-1"]
        FunctionURL["Lambda Function URL<br/>公共 HTTPS 入口"]
        ECR["Amazon ECR<br/>后端镜像"]
        Logs["CloudWatch Logs"]
        BlueSNS["SNS<br/>Blue Topic"]
        GreenSNS["SNS<br/>Green Topic"]
        BlueSQS["SQS<br/>Blue Queue + DLQ"]
        GreenSQS["SQS<br/>Green Queue + DLQ"]

        subgraph VPC["Dev VPC"]
            NAT["NAT Gateway"]

            subgraph AppA["Private App Subnet · AZ A"]
                LambdaA["Next.js Lambda ENI"]
                ALBA["Internal ALB Node"]
                ECSA["ECS Fargate Task"]
            end

            subgraph AppB["Private App Subnet · AZ B"]
                LambdaB["Next.js Lambda ENI"]
                ALBB["Internal ALB Node"]
                ECSB["ECS Fargate Task<br/>按 DesiredCount 调度"]
            end

            subgraph DBLayer["Private DB Subnets · 跨两个 AZ"]
                RDS["RDS PostgreSQL<br/>TCP 5432"]
            end

            CloudMap["AWS Cloud Map<br/>api.dev.personal-page.internal"]
        end
    end

    Browser -->|"HTTPS"| FunctionURL
    FunctionURL --> LambdaA
    FunctionURL --> LambdaB
    LambdaA -->|"HTTP 80"| ALBA
    LambdaB -->|"HTTP 80"| ALBB
    ALBA -->|"HTTP 8080"| ECSA
    ALBB -->|"HTTP 8080"| ECSB
    ECSA -->|"Blue Revision 发布任务"| BlueSNS
    ECSB -->|"Green Revision 发布任务"| GreenSNS
    BlueSNS --> BlueSQS
    GreenSNS --> GreenSQS
    BlueSQS -->|"Blue Revision 长轮询"| ECSA
    GreenSQS -->|"Green Revision 长轮询"| ECSB
    ECSA -->|"PostgreSQL + TLS + IAM Token"| RDS
    ECSB -->|"PostgreSQL + TLS + IAM Token"| RDS
    LambdaA --> NAT
    LambdaB --> NAT
    NAT --> GitHub
    ECR -.->|"拉取镜像"| ECSA
    ECR -.->|"拉取镜像"| ECSB
    ECSA -.->|"服务注册"| CloudMap
    ECSB -.->|"服务注册"| CloudMap
    LambdaA -.->|"日志"| Logs
    ECSA -.->|"日志"| Logs
```

图中的 Blue/Green 箭头表示 Service Revision 使用的消息通道，不表示 Revision 固定部署在某个
可用区；ECS 仍会按容量在两个 Private App Subnet 中调度任务。

图中的两个 Fargate Task 表示可跨可用区调度的能力。dev 默认
`BACKEND_DESIRED_COUNT=1`，因此正常情况下只有一个 Task；生产环境应使用至少两个。

## 网络分层

dev VPC 由三类子网组成：

| 子网 | 用途 | 默认路由 |
|---|---|---|
| Public | NAT Gateway | `0.0.0.0/0 → Internet Gateway` |
| Private App | Lambda ENI、internal ALB、ECS Task | `0.0.0.0/0 → NAT Gateway` |
| Private DB | RDS PostgreSQL | 只有 VPC local 路由 |

`PRIVATE_SUBNET_IDS` 传入两个不同可用区的 Private App Subnet。数据库使用单独的 DB Subnet
Group，不应把 DB Subnet ID 作为 `PRIVATE_SUBNET_IDS`，除非这些子网确实满足应用出站要求。

Lambda 需要通过 NAT 访问 GitHub API。ECS 也通过 NAT 访问 ECR、S3 和 CloudWatch；如果以后
增加相应 VPC Endpoint，可以减少这部分 NAT 流量，但 GitHub 访问仍然需要公网出站。

## 请求与安全组边界

```mermaid
flowchart LR
    Internet["Internet"]
    FunctionURL["Lambda Function URL"]
    LambdaSG["Lambda SG"]
    ALBSG["Internal ALB SG"]
    ECSSG["ECS Backend SG"]
    RDSSG["RDS SG"]

    Internet -->|"HTTPS"| FunctionURL
    FunctionURL --> LambdaSG
    LambdaSG -->|"TCP 80"| ALBSG
    ALBSG -->|"TCP 8080"| ECSSG
    ECSSG -->|"TCP 5432"| RDSSG
```

- Function URL 是唯一公共应用入口。
- ALB 使用 `internal` scheme，只接受 Lambda Security Group 的请求。
- ECS Task 只接受 ALB Security Group 到 `8080` 的请求。
- RDS Security Group 由 `DATABASE_SECURITY_GROUP_ID` 指定。应用栈创建一条
  `ECS Backend SG → RDS SG:5432` 入站规则。
- RDS 不需要且不应开放 `0.0.0.0/0:5432`。

## 数据库 IAM 认证

dev 环境不保存固定数据库密码。Task Definition 注入以下非敏感配置：

```text
DB_HOST
DB_PORT
DB_NAME
DB_USER
AWS_REGION
DB_SSL_ROOT_CERT
```

ECS Task Role 只允许访问指定的数据库资源和数据库用户：

```text
arn:aws:rds-db:<region>:<account>:dbuser:<database-resource-id>/<database-user>
```

数据库中必须存在同名 PostgreSQL 角色，并具有 IAM 和 migration 所需权限：

```sql
CREATE ROLE personal_page_app LOGIN;
GRANT rds_iam TO personal_page_app;
GRANT CONNECT ON DATABASE personal_page TO personal_page_app;
GRANT USAGE, CREATE ON SCHEMA public TO personal_page_app;
```

Go 后端在 pgx 每次创建新连接前生成 IAM Token。连接使用 RDS 原生 Endpoint、
`sslmode=verify-full` 和镜像中的 RDS Global CA Bundle。应用启动时会执行
`backend/migrations`；如果角色缺少 `public` schema 的 `CREATE` 权限，ECS 健康检查会失败并
触发 Deployment Circuit Breaker。

本地开发仍使用 `DATABASE_URL`，不依赖 AWS IAM。

## Cloud Map 的角色

ECS Service 注册为：

```text
api.dev.personal-page.internal
```

当前主请求链路固定为 `Lambda → internal ALB → ECS`。Cloud Map 不位于该链路中，它为未来的
VPC 内服务间发现预留。新增调用方时，还需要显式配置对应的 Security Group 入站规则。

## 资源归属

| 资源 | 创建方式 | 生命周期 |
|---|---|---|
| VPC、子网、路由、NAT、IGW | 发布前手工准备 | 独立于应用栈 |
| RDS、DB Subnet Group、RDS SG | 发布前手工准备 | 独立于应用栈 |
| ECR Repository | `infra/ecr.yaml` | dev/prod 共享并保留 |
| Lambda、Function URL | `infra/template.yaml` | dev 应用栈 |
| internal ALB、Target Group | `infra/template.yaml` | dev 应用栈 |
| ECS Cluster、Task Definition、Service | `infra/template.yaml` | dev 应用栈 |
| blue/green SNS Topic、SQS Queue 和 DLQ | `infra/template.yaml` | dev 应用栈 |
| Cloud Map Namespace、Service | `infra/template.yaml` | dev 应用栈 |
| 应用 IAM Role、Security Group | `infra/template.yaml` | dev 应用栈 |
| ECS Log Group | `infra/template.yaml` | 正常删栈时保留；首次建栈回滚时删除 |

## 发布参数

本地未提交的 `infra/parameters/dev.env` 应提供：

```bash
AWS_REGION=ap-southeast-1
ENVIRONMENT=dev
VPC_ID=vpc-xxxxxxxx
PRIVATE_SUBNET_IDS=subnet-app-a,subnet-app-b
DATABASE_ENDPOINT=database.xxxxxxxxx.ap-southeast-1.rds.amazonaws.com
DATABASE_PORT=5432
DATABASE_NAME=personal_page
DATABASE_USER=personal_page_app
DATABASE_RESOURCE_ID=db-xxxxxxxxxxxxxxxxxxxxxxxxxx
DATABASE_SECURITY_GROUP_ID=sg-xxxxxxxx
BACKEND_DESIRED_COUNT=1
BACKEND_CANARY_PERCENT=5
BACKEND_CANARY_BAKE_TIME_MINUTES=10
BACKEND_BAKE_TIME_MINUTES=10
```

`DATABASE_RESOURCE_ID` 使用 RDS `DbiResourceId` 或 Aurora `DbClusterResourceId`，不是控制台中的
普通实例名称。

## 发布流程

```mermaid
flowchart LR
    Start["scripts/deploy.sh"]
    Registry["创建或更新 ECR Stack"]
    Image["构建并推送 Go 镜像"]
    Front["构建 Next.js Lambda 产物"]
    SAM["SAM 部署 personal-page-dev<br/>自动轮换 blue/green lane"]
    Health["ECS Canary + ALB + DB 健康检查"]
    Done["输出 FrontUrl"]

    Start --> Registry --> Image --> Front --> SAM --> Health --> Done
```

执行：

```bash
set -a
source infra/parameters/dev.env
set +a
./scripts/deploy.sh
```

首次建栈失败会进入回滚。诊断时先查 CloudFormation 中第一个 `CREATE_FAILED`，再查看：

```bash
aws logs tail /ecs/personal-page/dev/backend \
  --region ap-southeast-1 \
  --since 1h
```

常见失败点包括数据库 schema 权限、`DATABASE_RESOURCE_ID` 或用户名不匹配、RDS Security
Group、Private App Subnet 缺少 NAT，以及 ECS 无法拉取 ECR 镜像。

## 按需停止和恢复

不使用 dev 时执行：

```bash
./scripts/stop-dev.sh
```

脚本删除 `personal-page-dev` 应用栈和 dev ECS 日志组，停止 RDS，删除 NAT Gateway 并释放
Elastic IP。VPC、子网、数据库存储和共享 ECR 保持不变。NAT 的公有子网和私有路由表等恢复
信息保存在未提交的 `infra/parameters/dev-stop.state.env`。

需要恢复时执行：

```bash
./scripts/start-dev.sh
```

恢复顺序为 `启动 RDS → 创建 NAT → 恢复私有路由 → 等待 RDS → deploy.sh`。RDS 只能连续停止
七天；超过七天会由 AWS 自动启动，因此长期停机仍需关注数据库状态和费用。
