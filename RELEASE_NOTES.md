# Gorge 2027.01.01-r1

## English

This release pairs with Phorge `2027.01.01-r1` at `569d64e40630c194eeea54766f51d143810a0f34`.

- Refresh the AWS SDK, Fiber, MySQL, Redis and Go platform dependencies.
- Update the release and reporting tools. Build the services with Go 1.27.5 and pinned Alpine 3.25.1 runtime images.

For deployment, use the exact source revisions and all fourteen service digests in `release-manifest.json`. Verify browser workflows, external mail delivery and recovery in the target environment.

## 中文

本版与 Phorge `2027.01.01-r1` 配对，Phorge 源码为 `569d64e40630c194eeea54766f51d143810a0f34`。

- 更新 AWS SDK、Fiber、MySQL、Redis 和 Go 平台依赖。
- 更新发布工具和测试报告流程，使用 Go 1.27.5 和固定摘要的 Alpine 3.25.1 运行镜像。

部署时使用 `release-manifest.json` 中的两个准确提交和 14 个服务镜像摘要。浏览器业务流程、外部邮件投递和恢复仍需在目标环境单独核验。
