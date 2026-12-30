# navidrome-fix

在 [Navidrome](https://github.com/navidrome/navidrome) 基础上改造的音乐服务器，配套安卓客户端
[Flint](https://github.com/ximo163/Flint)。上游原来的说明见 [README1.md](README1.md)。

代码基于上游提交 `88db1386`（2026-12-29）。

## 测试与构建

推到 `master` 或开 PR 会自动跑测试和 12 个平台的构建，产物在 Actions 页面下载。只改文档不会触发。
安装包和发布包只在推送 `v` 开头的标签时生成。
