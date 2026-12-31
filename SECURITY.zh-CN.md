[English](SECURITY.md) · **简体中文**

# 安全漏洞上报

Mochy 涉及模型渠道 API Key 等凭据托管、配对电脑的本机命令与文件执行、容器沙箱隔离以及登录鉴权。

如果你发现了安全漏洞，**请不要提交公开的 Issue、Pull Request 或在公开渠道讨论**，以免在修复发布前暴露利用细节。请统一通过 GitHub 私密漏洞报告提交：

https://github.com/mochyai/mochy/security/advisories/new

提交时请尽量附带：

- 受影响的版本、提交或部署形态（桌面、单机服务器、多实例云端）；
- 触发条件与最小复现步骤；
- 实际安全影响与权限边界突破范围。
