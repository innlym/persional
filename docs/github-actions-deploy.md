# 使用 GitHub Actions 发布到 AWS

仓库中的 [Deploy Workflow](../.github/workflows/deploy.yml) 使用 GitHub OIDC 获取 AWS
短期凭证，不保存 Access Key。推送到 `master` 会发布 `dev`；`prod` 只能从 Actions 页手工选择。

工作流仍调用 `scripts/deploy.sh`，因此本地发布和 GitHub Actions 使用同一套构建、ECR 推送、
SAM 部署及 blue/green Lane 切换逻辑。同一环境的发布会排队执行，不会并发切换 Lane。

## 1. 配置 AWS OIDC Provider

在 IAM 控制台进入 **Identity providers**，创建 OpenID Connect Provider：

- Provider URL：`https://token.actions.githubusercontent.com`
- Audience：`sts.amazonaws.com`

每个 AWS 账号只需创建一次。如果列表中已经存在该 Provider，不要重复创建。

## 2. 配置发布角色的信任策略

在 IAM 控制台进入 **Roles**，打开发布角色，选择 **Trust relationships** →
**Edit trust policy**。下面是信任策略，不是角色的 Permissions policy：

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": {
        "Federated": "arn:aws:iam::<AWS_ACCOUNT_ID>:oidc-provider/token.actions.githubusercontent.com"
      },
      "Action": "sts:AssumeRoleWithWebIdentity",
      "Condition": {
        "StringEquals": {
          "token.actions.githubusercontent.com:aud": "sts.amazonaws.com"
        },
        "StringLike": {
          "token.actions.githubusercontent.com:sub": [
            "repo:<GITHUB_ORG>/<GITHUB_REPOSITORY>:environment:dev",
            "repo:<GITHUB_ORG>/<GITHUB_REPOSITORY>:environment:prod"
          ]
        }
      }
    }
  ]
}
```

将三个尖括号占位符替换为真实值。更严格的做法是为 `dev` 和 `prod` 分别创建角色，每个角色的
`sub` 只允许对应 Environment。若组织启用了 GitHub 的不可变 OIDC 声明，应按照组织规则改用
repository/environment ID 条件，而不是名称条件。

角色的 **Permissions** 需要覆盖 CloudFormation/SAM、ECR、ECS、ELB、Lambda、CloudWatch、
Logs、SNS、SQS、Service Discovery、Route 53、S3，以及模板创建/更新 IAM Role 所需的权限。
还必须允许：

- 把 `${PROJECT_NAME}-${ENVIRONMENT}-*` 角色传给 ECS、ECS Tasks 和 Lambda（`iam:PassRole`）。
- 读取和更新 ECS Service（`ecs:DescribeServices`、`ecs:UpdateService`），用于从旧版 Cloud Map
  注册一次性迁移到原生 Canary 发布。
- 为 ECS 和 ELB 创建 Service-linked Role（`iam:CreateServiceLinkedRole`）。
- 读取当前 AWS 身份（`sts:GetCallerIdentity`）。

现阶段可把之前创建的发布权限策略作为该角色的 inline policy。后续应给 CloudFormation 配置独立
execution role，再把 GitHub 角色收敛为 CloudFormation、ECR、S3 和 `iam:PassRole` 的最小权限。

## 3. 创建 GitHub Environments

在 GitHub 仓库进入 **Settings** → **Environments**，分别创建 `dev` 和 `prod`。在每个
Environment 的 **Environment variables** 中添加：

| 变量 | 示例或说明 |
|---|---|
| `AWS_ACCOUNT_ID` | 12 位 AWS 账号 ID；用于防止 OIDC 凭证落入错误账号 |
| `AWS_DEPLOY_ROLE_ARN` | `arn:aws:iam::<account>:role/<role-name>` |
| `AWS_REGION` | 默认 `ap-southeast-1` |
| `PROJECT_NAME` | 默认 `personal-page` |
| `VPC_ID` | 应用 VPC ID |
| `PRIVATE_SUBNET_IDS` | 至少两个不同 AZ 的私有子网，逗号分隔 |
| `DATABASE_ENDPOINT` | RDS/Aurora 原生 writer Endpoint |
| `DATABASE_PORT` | 默认 `5432` |
| `DATABASE_NAME` | PostgreSQL 数据库名 |
| `DATABASE_USER` | 已授予 `rds_iam` 的应用角色 |
| `DATABASE_RESOURCE_ID` | `DbClusterResourceId` 或 `DbiResourceId` |
| `DATABASE_SECURITY_GROUP_ID` | 数据库安全组 ID |
| `BACKEND_DESIRED_COUNT` | dev 默认 1，prod 建议至少 2 |
| `BACKEND_CANARY_PERCENT` | 默认 5 |
| `BACKEND_CANARY_BAKE_TIME_MINUTES` | 默认 10 |
| `BACKEND_BAKE_TIME_MINUTES` | 默认 10，需覆盖旧 Queue 的排空时间 |

这些是基础设施标识和发布参数，放在 Environment variables 即可。GitHub API Token 继续保存在
AWS SSM SecureString `/personal-page/<environment>/github-access-token`，不要复制到 GitHub。

不要创建 `BACKEND_LANE` 变量；工作流依靠 `deploy.sh` 读取当前栈并自动选择另一条 Lane。

在 `prod` Environment 中配置 **Required reviewers**，并限制允许部署的分支为 `master`。这样即使
有人手工触发生产发布，也必须经过 GitHub Environment 审批后才会取得 AWS 凭证。

## 4. 首次运行

1. 打开仓库 **Actions** → **Deploy** → **Run workflow**。
2. 选择 `dev` 并运行。
3. 在 `Configure AWS credentials with OIDC` 步骤确认成功取得预期账号的身份。
4. 等待 Canary 完成，并确认最后的 `/api/health` 检查通过。
5. 验证 CloudFormation、ECS 两条消息 Queue 和 DLQ 后，再启用生产发布。

若 OIDC 步骤出现 `Not authorized to perform sts:AssumeRoleWithWebIdentity`，优先检查角色 ARN、
OIDC audience、仓库的 owner/repository 名称，以及信任策略中的 Environment 名称是否完全一致。
