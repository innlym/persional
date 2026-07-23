# Go 后端

这是个人页面项目基于 [Gin](https://gin-gonic.com/) 构建的 Go 后端，使用 PostgreSQL 持久化数据。同一个 GitHub 用户名（忽略大小写）再次保存时会更新原记录，不会产生重复数据。

## 本地启动

需要 Go 1.24 或更高版本，以及 Docker Compose。

首先启动本地 PostgreSQL：

```bash
cd backend
docker compose up -d postgres
```

本地数据库配置如下：

- 地址：`localhost:5432`
- 数据库：`personal_page`
- 用户名：`personal_page`
- 密码：`personal_page`
- 默认连接串：`postgres://personal_page:personal_page@localhost:5432/personal_page?sslmode=disable`

然后启动后端：

```bash
go mod download
cp .env.example .env
# 编辑 .env，填写 GITHUB_ACCESS_TOKEN
go run .
```

服务启动时会检查数据库连接并自动执行 `migrations` 目录中的幂等迁移。服务默认监听 <http://localhost:8080>，健康检查地址为 <http://localhost:8080/health>，健康检查也会验证数据库连接。

可通过环境变量修改配置：

- `ADDRESS`：监听地址，默认为 `:8080`。
- `DATABASE_URL`：本地开发使用的 PostgreSQL 连接串；未设置 `DB_HOST` 时默认连接本地 `personal_page` 数据库。
- `DB_HOST`、`DB_PORT`、`DB_NAME`、`DB_USER`：AWS 部署使用的 RDS IAM 数据库配置。
- `AWS_REGION`：RDS 所在区域，用于签发 IAM 数据库认证 Token。
- `DB_SSL_ROOT_CERT`：RDS CA Bundle 路径，镜像内默认为 `/etc/ssl/certs/aws-rds-global-bundle.pem`。
- `CORS_ALLOWED_ORIGIN`：允许跨域访问的来源，默认为 `*`。
- `GITHUB_ACCESS_TOKEN`：仅供本地开发使用的 GitHub Token；设置后优先于 SSM。
- `GITHUB_TOKEN_PARAMETER_NAME`：AWS 环境中的 SSM SecureString 参数名称。

程序启动时会自动加载未提交的 `.env`。也可以在启动前手工导出变量，例如：

```bash
export DATABASE_URL='postgres://personal_page:personal_page@localhost:5432/personal_page?sslmode=disable'
go run .
```

停止本地数据库：

```bash
docker compose down
```

数据库数据存放在 Docker 命名卷 `personal_page_postgres_data` 中，执行普通的 `docker compose down` 后仍会保留。

## 查询并保存 GitHub 用户

`POST /api/github/profile`

```bash
curl -X POST http://localhost:8080/api/github/profile \
  -H 'Content-Type: application/json' \
  -d '{"username":"octocat"}'
```

后端会读取 Token、调用 GitHub 用户 API，并将公开资料写入 PostgreSQL。首次保存返回 HTTP `201`，更新已有用户返回 HTTP `200`；响应包含 `github` 和 `saved` 两部分。

## 保存或更新 GitHub 用户

`POST /api/users`

请求示例：

```bash
curl -X POST http://localhost:8080/api/users \
  -H 'Content-Type: application/json' \
  -d '{
    "github_username": "octocat",
    "name": "The Octocat",
    "bio": "GitHub mascot",
    "avatar_url": "https://github.com/images/error/octocat_happy.gif",
    "profile_url": "https://github.com/octocat",
    "company": "GitHub",
    "location": "San Francisco",
    "blog": "https://github.blog",
    "email": "octocat@github.com"
  }'
```

`github_username` 为必填字段。首次保存返回 HTTP `201`，更新已有用户返回 HTTP `200`。响应包含完整用户内容，以及后端生成的 `id`、`created_at` 和 `updated_at`。

## 查询所有用户

`GET /api/users`

```bash
curl http://localhost:8080/api/users
```

响应示例：

```json
{
  "users": [
    {
      "id": "5ad9c4ba959917d00c0a66a4741bc77e",
      "github_username": "octocat",
      "name": "The Octocat",
      "bio": "GitHub mascot",
      "avatar_url": "https://github.com/images/error/octocat_happy.gif",
      "profile_url": "https://github.com/octocat",
      "company": "GitHub",
      "location": "San Francisco",
      "blog": "https://github.blog",
      "email": "octocat@github.com",
      "created_at": "2026-07-20T08:00:00Z",
      "updated_at": "2026-07-20T08:00:00Z"
    }
  ]
}
```

## 编辑或删除用户

- `PUT /api/users/:id`：使用与保存接口相同的 JSON 字段完整更新一条记录。
- `DELETE /api/users/:id`：删除指定记录，成功时返回 HTTP `204`。

## 测试

```bash
go test ./...
```

## Fargate 镜像与发布

`Dockerfile` 使用多阶段构建生成非 root、精简的 Go 运行镜像，并包含 ECS 容器健康检查
需要的 `wget` 和用于 `verify-full` 的 AWS RDS CA Bundle。在仓库根目录可以本地构建：

```bash
docker build --platform linux/amd64 -t personal-page-backend:local backend
```

ECR、ECS/Fargate、internal ALB 和 Cloud Map 都由根目录 `infra/` 管理。AWS 部署不保存数据库
密码：pgx 在每次创建新连接前，使用 ECS Task Role 动态签发 RDS IAM Token。GitHub Token 则由
后端通过 ECS Task Role 从 SSM SecureString 读取并缓存五分钟。完整发布方式见 `infra/README.md`。
