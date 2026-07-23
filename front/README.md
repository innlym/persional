# 前端

这是一个打包为小型独立 ZIP 包、用于 AWS Lambda 的 Next.js 前端项目。
该函数使用 [AWS Lambda Web Adapter](https://github.com/aws/aws-lambda-web-adapter) Layer，因此无需 Docker 镜像，仍可正常使用 Next.js 路由、服务器组件和路由处理程序。

## 本地开发

```bash
npm ci
npm run dev
```

打开 <http://localhost:3000>。健康检查端点位于 <http://localhost:3000/api/health>。

浏览器只访问 Next.js 提供的同源 `/api/*` BFF 接口。BFF 默认连接 `http://localhost:8080` 的 Go API；部署或连接其他后端时，请设置仅服务端可见的运行时环境变量：

```bash
export BACKEND_API_BASE_URL='https://api.example.com'
```

浏览器只提交 GitHub 用户名，BFF 将请求转发到 Go API 并立即显示“任务已提交”。GitHub 查询由后端通过 SNS/SQS 异步完成，记录页显示所有任务状态；前端 Lambda 不持有 Token，也不会暴露 Go API 地址。

## 验证生产构建

```bash
npm run build
npm run start:standalone
```

独立服务器不会自行复制静态资源。`npm run build:lambda` 会将 `public`、`.next/static`、追踪到的服务器依赖项以及可执行启动脚本复制到 `.lambda` 中。

## Lambda 产物

前置条件：Node.js 24。生成 Lambda 部署目录无需安装 Docker。

```bash
npm run build:lambda
```

Node.js 构建脚本会在 `front/.lambda` 创建可部署目录。整套系统的 SAM 模板已迁移到
根目录 `infra/template.yaml`，请从仓库根目录执行 `./scripts/deploy.sh`；该流程会自动把 internal
ALB 地址注入 `BACKEND_API_BASE_URL`，不再手工传递后端 URL。

函数 URL 有意使用 `AuthType: NONE`。对于私有站点，请将其改为 `AWS_IAM`。对于公开的生产站点，建议在函数 URL 前配置 CloudFront，以添加自定义域名、TLS 策略、缓存和 WAF 防护。

## 运行时说明

- Lambda Web Adapter 监听 `3000` 端口，并在冷启动期间检查 `/api/health`。
- `run.sh` 通过 Web Adapter 执行包装器启动独立的 Next.js 服务器。
- 该函数使用缓冲响应，与默认的 Function URL 调用模式兼容。
- 默认分配 1024 MB 内存，超时时间为 30 秒。观察生产流量后，可在 `template.yaml` 中调整这些值。
- 应用使用系统字体，避免在 CI 构建和 Lambda 冷启动期间下载远程字体。
- 由于 Lambda 的部署文件系统为只读，Next.js 图像转换功能已禁用。如有需要，请通过 CloudFront 或图像 CDN 提供优化后的图像。
- 不要依赖本地文件系统进行持久化缓存或上传。Lambda 实例是临时的，因此请使用 S3 或其他共享服务。
