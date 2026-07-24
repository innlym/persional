# AWS 发布配置

## 资源边界

- `ecr.yaml`：跨环境共用的后端 ECR Repository。仓库使用 `Retain` 策略，删除栈不会删除镜像。
- `template.yaml`：每个环境独立的 Lambda、internal ALB、ECS/Fargate、blue/green SNS/SQS 通道、死信队列、IAM、日志组和安全组。
- `synthetics.yaml`：独立的 CloudWatch Synthetics 健康巡检、制品 S3 Bucket、最小权限 IAM Role 和失败告警。
- `samconfig.toml`：SAM 默认区域及交互式部署默认值；自动发布脚本会显式传入关键参数。

模板有意不创建 VPC、NAT Gateway 或 PostgreSQL。它们通常具有独立生命周期，
并且删除或重建的风险高于应用计算资源。

## 前置条件

- AWS CLI、AWS SAM CLI、Docker、Node.js 24 和 npm。
- 已有一个 VPC，以及至少两个位于不同可用区的私有子网。
- 私有子网能够访问 GitHub、SNS、SQS、ECR、S3 和 CloudWatch Logs；可以使用 NAT，
  也可以按服务配置 VPC Endpoint。由于 Go 后端会调用 GitHub API，仅有 AWS VPC Endpoint 不足以
  支持全部功能。
- RDS/Aurora PostgreSQL 已启用 IAM 数据库认证，并与 ECS 所在 VPC 网络互通。
- 已创建专用 PostgreSQL 登录角色并执行 `GRANT rds_iam`。模板会让数据库安全组只允许
  ECS 后端安全组访问 PostgreSQL 端口。

## 准备 IAM 数据库用户

先取得集群发布参数，并确认 `IAMDatabaseAuthenticationEnabled` 为 `true`：

```bash
aws rds describe-db-clusters \
  --db-cluster-identifier <cluster-name> \
  --region ap-southeast-1 \
  --query 'DBClusters[0].{Endpoint:Endpoint,Port:Port,Database:DatabaseName,MasterUser:MasterUsername,ResourceId:DbClusterResourceId,IAMEnabled:IAMDatabaseAuthenticationEnabled,SecurityGroups:VpcSecurityGroups[].VpcSecurityGroupId}'
```

把 `Endpoint`、`Port`、`Database`、`ResourceId` 和一个实际附加到数据库的安全组 ID 分别写入
发布参数。对于非集群 RDS 实例，使用 `describe-db-instances` 返回的 `DbiResourceId`。

应用用户名必须和 IAM policy 资源末尾的名称完全一致，包括大小写。以管理员身份连接数据库后执行：

```sql
CREATE ROLE personal_page_app LOGIN;
GRANT rds_iam TO personal_page_app;
GRANT CONNECT ON DATABASE personal_page TO personal_page_app;
GRANT USAGE, CREATE ON SCHEMA public TO personal_page_app;
```

不要给该角色设置或保存长期密码。应用启动时会通过 ECS Task Role 签发 Token；模板将权限限定为：

```text
arn:aws:rds-db:<region>:<account>:dbuser:<database-resource-id>/personal_page_app
```

必须使用 AWS 提供的真实 RDS Endpoint，不能使用自定义 Route 53 域名。容器使用 RDS Global
CA Bundle 和 `sslmode=verify-full` 验证数据库身份。

## 配置并发布

推荐通过 GitHub Actions 和 OIDC 发布，仓库、AWS Role 及 Environment 的配置见
[GitHub Actions 发布说明](../docs/github-actions-deploy.md)。以下步骤保留给本地发布和故障排查；
两种方式都会调用同一个 `scripts/deploy.sh`。

发布前，在与应用相同的 AWS Region 创建名为
`/personal-page/dev/github-access-token`（生产环境使用 `/personal-page/prod/github-access-token`）
的 Parameter Store 参数，类型选择 `SecureString`，值为 GitHub Personal Access Token。参数值不要写入本仓库；
使用默认 `alias/aws/ssm` KMS Key 时无需额外的 KMS 权限。

如果修改了 `PROJECT_NAME` 或 `ENVIRONMENT`，参数路径相应为
`/<project-name>/<environment>/github-access-token`。

复制参数示例到一个不会提交的文件：

```bash
cp infra/parameters/dev.env.example infra/parameters/dev.env
```

填写实际值后加载并发布：

```bash
set -a
source infra/parameters/dev.env
set +a
./scripts/deploy.sh
```

主要参数：

| 参数 | 含义 |
|---|---|
| `AWS_REGION` | AWS 区域，默认 `ap-southeast-1` |
| `ENVIRONMENT` | `dev` 或 `prod` |
| `VPC_ID` | Lambda、ALB、ECS 使用的 VPC |
| `PRIVATE_SUBNET_IDS` | 至少两个逗号分隔的私有子网 ID |
| `NAT_PUBLIC_SUBNET_ID` | 可选；恢复 dev 时创建 NAT Gateway 的公有子网 |
| `PRIVATE_ROUTE_TABLE_IDS` | 可选；恢复 dev 时更新的私有路由表 ID，多个值用逗号分隔 |
| `DATABASE_ENDPOINT` | RDS/Aurora 原生 writer Endpoint |
| `DATABASE_INSTANCE_ID` / `DATABASE_CLUSTER_ID` | 可选；数据库标识，未设置时根据 Endpoint 自动查找 |
| `DATABASE_PORT` | PostgreSQL 端口，默认 `5432` |
| `DATABASE_NAME` | 数据库名 |
| `DATABASE_USER` | 已授予 `rds_iam` 的 PostgreSQL 角色 |
| `DATABASE_RESOURCE_ID` | Aurora `DbClusterResourceId` 或 RDS `DbiResourceId` |
| `DATABASE_SECURITY_GROUP_ID` | 数据库当前使用的安全组 ID |
| `BACKEND_DESIRED_COUNT` | Fargate Task 数量，默认 1 |
| `BACKEND_CANARY_PERCENT` | 首阶段发送到新后端版本的 HTTP 流量百分比，默认 5 |
| `BACKEND_CANARY_BAKE_TIME_MINUTES` | Canary 流量观察时间，默认 10 分钟 |
| `BACKEND_BAKE_TIME_MINUTES` | 全量切换后保留旧版本的时间，默认 10 分钟 |
| `BACKEND_LANE` | 可选的 `blue`/`green` 紧急覆盖；正常由发布脚本自动轮换 |

发布脚本给镜像使用当前 Git commit 的短 SHA 标签，并把带标签的不可变 URI传给任务定义。
正式生产环境建议把 `BACKEND_DESIRED_COUNT` 设置为至少 2。

## 后端灰度发布

后端使用 ECS 原生 Canary 和两个 ALB Target Group。默认先把 5% HTTP 流量切给新 Service
Revision，等待 10 分钟后切到 100%，再保留旧 Revision 10 分钟。任一 Target Group 在部署期间
返回 5xx 会触发 CloudWatch Alarm 和自动回滚。

API 和异步 Worker 仍运行在同一个容器中，但消息不会在新旧 Worker 间竞争。模板维护两个可轮换
的消息通道：原有 Topic/Queue 作为 `blue`，新增 Topic/Queue 作为 `green`。每个 Revision 通过
`QUERY_LANE` 选择自己的 Topic 和 Queue，消息同时携带 `worker_lane` 属性用于追踪。因此 5%
新版 HTTP 请求产生的异步任务也只进入新版 Worker 通道。

`scripts/deploy.sh` 会读取栈当前的 `BackendLane` 并为下一版本选择另一通道。首次创建栈使用
`blue`；从不含该参数的旧栈迁移时使用 `green`。旧版本继续使用原有 blue Topic/Queue，不依赖
Subscription Filter 的传播时效，因此不会在迁移窗口丢失或混投。不要在一次部署过程中重复运行
第二个发布命令。

由于 API 和 Worker 尚未拆成独立 Service，旧 Revision 只会保留到 `BACKEND_BAKE_TIME_MINUTES`
结束。这个值必须大于旧通道清空所需时间；发布期间应观察两个 Queue 的
`ApproximateNumberOfMessagesVisible` 和 DLQ。若业务可能长时间积压，应先延长该时间，或者在
旧 Revision 终止前回滚并处理积压。消息本身仍按各 Queue 的保留期保存，但旧通道停止消费后
不会自动转移到新通道。

执行发布的 IAM Principal 还必须能把模板创建的负载均衡基础设施 Role 传给 ECS，即具有针对该
Role 且 `iam:PassedToService=ecs.amazonaws.com` 的 `iam:PassRole` 权限。从旧版 Cloud Map
配置首次迁移到 Canary 时，发布脚本还会直接调用 `ecs:DescribeServices` 和 `ecs:UpdateService`，
先在 `ROLLING` 策略下移除不兼容的 service registry；后续发布不会重复执行该迁移。

## 部署 Synthetics 巡检

应用栈部署完成后，取得 `FrontUrl`，并让 Canary 请求公开的 `/api/health` 接口：

```bash
front_url="$(aws cloudformation describe-stacks \
  --region ap-southeast-1 \
  --stack-name personal-page-dev \
  --query 'Stacks[0].Outputs[?OutputKey==`FrontUrl`].OutputValue' \
  --output text)"

aws cloudformation deploy \
  --region ap-southeast-1 \
  --stack-name personal-page-dev-synthetics \
  --template-file infra/synthetics.yaml \
  --capabilities CAPABILITY_IAM \
  --parameter-overrides \
    CanaryName=pp-dev-health \
    "TargetUrl=${front_url}api/health"
```

默认每 5 分钟巡检一次，并同时验证 HTTP 状态码和响应 JSON 中的 `status: ok`。连续两个
周期失败（或没有数据）后，`${CanaryName}-failed` CloudWatch Alarm 进入 `ALARM`。模板不默认
绑定通知目标；需要通知时，可为该 Alarm 增加 SNS `AlarmActions`。

巡检成功和失败记录保留 31 天，S3 制品也通过 Lifecycle 在 31 天后清理。为避免删除非空桶导致
CloudFormation 删除失败，制品桶在删除栈后会保留；确认不再需要其中数据后再手工删除。

## 停止和恢复 dev

```bash
./scripts/stop-dev.sh
./scripts/start-dev.sh
```

`stop-dev.sh` 会在 `infra/parameters/dev-stop.state.env` 保存 NAT 公有子网、私有路由表和数据库
标识，然后删除 dev 应用栈、删除保留的 dev ECS 日志组、暂停数据库、删除 NAT Gateway 并释放
Elastic IP。状态文件已被 Git 忽略。

`start-dev.sh` 使用状态文件或 `dev.env` 中显式配置的 `NAT_PUBLIC_SUBNET_ID` 和
`PRIVATE_ROUTE_TABLE_IDS` 重建公网出口，等待数据库可用，然后调用现有发布脚本。共享 ECR、
VPC 和数据库数据不会被停机脚本删除。

## 安全边界

- Lambda Function URL 是唯一的公共入口。
- Lambda 不持有 GitHub Token，只把查询请求代理到 Go 后端。
- ALB 是 internal，只接受 Lambda 安全组到 80 端口的请求。
- ECS Task 只接受 ALB 安全组到 8080 端口的请求。
- ECS Task Role 只能读取当前项目和环境对应的 GitHub Token SSM 参数；后端在进程内缓存五分钟。
- ECS Task Role 只能向 blue/green 查询 Topic 发布，并从对应查询 Queue 消费；每个通道中的消息失败三次后由 SQS 转入各自保留 14 天的死信队列。
- 为便于学习和观察异步状态，每次消费会等待 5 秒，并有 50% 概率产生模拟失败；模拟失败同样遵循三次重试和 DLQ 策略。
- 数据库安全组只接受 ECS 后端安全组到 PostgreSQL 端口的请求。
- ECS Task Role 只能以指定数据库用户对指定数据库资源执行 `rds-db:connect`；连接池为每个
  新连接动态生成短期 Token，不保存数据库密码。

## 手工验证模板

```bash
sam validate --lint --template-file infra/template.yaml
sam validate --lint --template-file infra/ecr.yaml
sam validate --lint --template-file infra/synthetics.yaml
```

`sam validate --lint` 会在本地检查主 SAM 模板、ECR 和 Synthetics CloudFormation 模板。
