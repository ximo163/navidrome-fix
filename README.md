# navidrome-fix

在 [Navidrome](https://github.com/navidrome/navidrome) 基础上改造的音乐服务器，配套安卓客户端
[Flint](https://github.com/ximo163/Flint)。上游原来的说明见 [README1.md](README1.md)。

代码基于上游提交 `88db1386`（2026-12-29）。

## 新增的功能

- 用户在手机上传歌曲，进自己的个人库或公共库；同一个文件只存一份
- 不同账户的个人库互相看不到；公共库的歌只有管理员能删，上传者可以改
- 改歌名、文件名后，别人的收藏和歌单不受影响
- 删除的歌按目录结构进回收站，可以恢复
- 给歌曲加自己的标签
- 播放分析：可能不喜欢的、反复听的、从没听完的、常跳过的

产品规则见 [specs/user-music.md](specs/user-music.md)，配置项、接口和实现见 [docs/user-music.md](docs/user-music.md)。

## 测试与构建

推到 `master` 或开 PR 会自动跑测试和 12 个平台的构建，产物在 Actions 页面下载。只改文档不会触发。
安装包和发布包只在推送 `v` 开头的标签时生成。
