# navidrome-fix

在 [Navidrome](https://github.com/navidrome/navidrome) 基础上改造的音乐服务器，配套安卓客户端
[Flint](https://github.com/ximo163/Flint)。上游原来的说明见 [README1.md](README1.md)。

代码基于上游提交 `88db1386`（2026-12-29）。

## 新增的功能

- 用户在手机上传歌曲，进自己的个人库或公共库；同一个文件只存一份
- 不同账户的个人库互相看不到；公共库的歌只有管理员能删，上传者可以改
- 改歌名、文件名后，别人的收藏和歌单不受影响
- 在硬盘上挪动文件、用别的软件改标签后，收藏也不丢：按音频内容认歌
- 像文件管理器一样看目录，移动、改名、新建、删除
- 删除的歌按目录结构进回收站，可以恢复
- 给歌曲加自己的标签
- 播放分析：反复听的、从没听完的、常跳过的；切歌多的，分清是不喜欢还是听烦了

产品规则见 [specs/user-music.md](specs/user-music.md)，配置项、接口和实现见 [docs/user-music.md](docs/user-music.md)。

## 用 Docker 部署

镜像由 Actions 构建，支持 amd64 和 arm64，服务器上不需要装 Go，也不用编译。

```yaml
# docker-compose.yml
services:
  navidrome:
    image: ghcr.io/ximo163/navidrome-fix:develop
    container_name: navidrome
    restart: unless-stopped
    ports:
      - "4533:4533"
    environment:
      ND_MUSICFOLDER: /nd/music
      ND_DATAFOLDER: /nd/data
      # 每天凌晨 4 点备份数据库，留最近 7 份
      ND_BACKUP_PATH: /nd/backup
      ND_BACKUP_SCHEDULE: "0 4 * * *"
      ND_BACKUP_COUNT: 7
      TZ: Asia/Shanghai
    volumes:
      - /srv/navidrome:/nd
```

先建好 `/srv/navidrome/music`（放歌）和 `/srv/navidrome/data`（数据库、个人库、回收站），再运行：

```bash
docker compose pull && docker compose up -d
```

升级也是这一条命令。升级可能改动数据库，先停下服务并备份 `data` 目录里的 `navidrome.db`。

### 换服务器或重装

播放记录、收藏、歌单、标记和账号都在数据库里，带着它就不用从头来：

1. 把整个 `/srv/navidrome` 复制到新服务器，用同一份 `docker-compose.yml` 启动即可。
2. 如果 `data/navidrome.db` 丢了或坏了，停下服务，把 `backup` 里最新的 `navidrome_backup_….db` 复制成
   `data/navidrome.db`。`data` 里旧的 `navidrome.db-wal`、`navidrome.db-shm` 要先移走。

备份和原数据在同一块硬盘上，硬盘坏了会一起丢。建议定期把 `backup` 目录复制到别处。

**不要把音乐目录和数据目录分成两个挂载。** 那样即使在同一块硬盘上，容器里也建不了硬链接，
同一首歌在公共库和个人库里会各占一份空间。

## 测试与构建

推到 `master` 或开 PR 会自动跑测试和 12 个平台的构建，产物在 Actions 页面下载。只改文档不会触发。
推到 `master` 还会更新 Docker 镜像的 `develop` 标签。
安装包和发布包只在推送 `v` 开头的标签时生成。
