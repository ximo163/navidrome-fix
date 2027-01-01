# 开发说明：用户自己管理歌曲

产品规则在 [../specs/user-music.md](../specs/user-music.md)，这里写怎么实现、怎么配置、怎么测。

## 代码在哪

| 位置 | 内容 |
|---|---|
| `core/songs` | 上传、改信息、文件管理、回收站，以及谁能做什么 |
| `core/playstats` | 从播放记录猜是不喜欢还是听烦了。只做计算，不碰数据库 |
| `core/audiohash` | 算音频部分的 MD5；`keeper.go` 在后台给留着的歌补算 |
| `scanner/match_by_audio.go` | 扫描时按音频找回换了位置的歌 |
| `server/nativeapi/songs.go`、`files.go`、`labels.go`、`play_stats.go`、`verdicts.go` | 接口 |
| `persistence/song_upload_repository.go` 等四个 | 上传记录、回收站、标签、播放记录 |
| `db/migrations/20261230140000_add_user_music.sql` | 4 张新表，`library` 表加一列 `owner_id` |
| `db/migrations/20261231120000_add_song_audio_hash.sql` | 每首留着的歌的 MD5 |

`library.owner_id` 为空是公共库，否则是该用户的个人库。

## 为什么这样做

**改名不丢收藏。** 收藏、歌单、播放记录都认歌曲 ID，扫描器按“音乐库 + 路径”找回 ID。
所以改文件名时磁盘和数据库路径在同一步里改，ID 不变。改名期间用 `scanner.LockForMaintenance` 挡住扫描，
否则改名前就读过目录的扫描会把旧文件名当成另一首歌导入。

**改标签先改副本。** 文件可能与别人库里的是同一份（硬链接），直接改会改到别人的。改完用 `checkEdit` 比对副本和
原文件，通过了才替换。ID3 的各帧由 `readID3Frames` 自己读一遍，因为标签库会悄悄丢掉它不认识的帧
（如 ID3v2.3 的 `RVAD`），只用标签库前后对比发现不了。标签库写 MP3 时一律写成 ID3v2.4。

**按音频认歌要提前算 MD5**，文件挪走后旧位置就读不到了。收藏、歌单、标签的入口很多，所以不逐个挂钩，
而是每分钟查一次哪些留着的歌还没算过、或文件变过。

**按音频认歌排在扫描器原有规则之前。** 原有规则靠标签和大小，没有标签、文件名和大小又都一样的歌在它看来是同一首，
移动时收藏会互换。找不到相同音频的，记进 `audioNotFound`，不许原有规则再把它配给同格式的歌。

**猜测在内存里算，不用 SQL。** 要看先后顺序（以前听完、后来才切）和相邻的几首歌，SQL 写不清楚。
每次读出该用户的全部记录，一天听 50 首的话一年不到 2 万条。

**播放过的歌也算留着的歌。** 否则没收藏的歌同时换了位置和标签后，播放记录就断了，会重新被猜成不喜欢。
代价是第一次启动时，播放过的歌每首都要完整读一遍；只读一次，文件变了才重读。音乐放在网盘上、读取费流量的，
可以把 `AudioHash.Enabled` 关掉。

**时长只用来缩小范围。** 改标签后文件大小会变，不能用大小筛选。只有留着的歌不见了，才去读时长相差 1 秒以内的
新文件，读过的结果存下来不再重读。

**移动文件和改数据库在同一把锁里做**，期间不许扫描。移动后把歌曲的文件时间清零，让下一次扫描重新读它并更新专辑。

**回收站里的歌仍是数据库里的“丢失”记录**，这样收藏才留得住。为此：

- 扫描器识别“文件被移动”时跳过它们，清理丢失文件时也跳过。
- 它们的路径换成 `.trash/<id>/...`，原路径另存。否则同名新文件会被扫描器当成这首歌回来了。

**扫描器有三处行为与上游不同：**

- 改一首歌的专辑名时，只有旧专辑已经没有歌了，才把对旧专辑的收藏搬到新专辑。上游总是搬。
- 公共库里丢失的歌，不会被当成“移动”到某个人的个人库。否则大家的收藏会跟着进入别人看不到的地方。
- 扫描中途被取消（如关服务器）时，第一阶段直接以“已取消”结束，不再去标记丢失的目录。
  上游会当成已经走完，去读还在被修改的目录清单。写库用的是同一个已取消的信号，所以没有误标过歌，
  但测试会偶发报数据竞争（2027-01-01 `master` 因此没能发布镜像）。

**去重不存全库的哈希。** 先按文件大小筛，再只对同样大小的文件算哈希，不需要给已有的歌建索引。

## 配置

| 配置项 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `Upload.Enabled` | `ND_UPLOAD_ENABLED` | `true` | 是否允许上传 |
| `Upload.MaxFileSize` | `ND_UPLOAD_MAXFILESIZE` | `1GB` | 单个文件上限 |
| `Upload.PublicLibraryID` | `ND_UPLOAD_PUBLICLIBRARYID` | `1` | 公共上传默认进哪个库 |
| `Upload.PersonalFolder` | `ND_UPLOAD_PERSONALFOLDER` | `<数据目录>/personal` | 个人库放在哪 |
| `Trash.Folder` | `ND_TRASH_FOLDER` | `<数据目录>/trash` | 回收站放在哪 |
| `AudioHash.Enabled` | `ND_AUDIOHASH_ENABLED` | `true` | 是否按音频认歌 |
| `AudioHash.Interval` | `ND_AUDIOHASH_INTERVAL` | `1m` | 多久查一次要算的歌。`0` 表示不在后台算 |
| `PlayStats.CompletedPercent` | `ND_PLAYSTATS_COMPLETEDPERCENT` | `90` | 听到百分之几算听完 |
| `PlayStats.DislikeMinSkips` | `ND_PLAYSTATS_DISLIKEMINSKIPS` | `3` | 至少跳过几次才猜不喜欢 |
| `PlayStats.DislikeMinDays` | `ND_PLAYSTATS_DISLIKEMINDAYS` | `3` | 至少在几个不同的日子跳过 |
| `PlayStats.DislikeSkipPercent` | `ND_PLAYSTATS_DISLIKESKIPPERCENT` | `60` | 跳过占播放次数的百分比 |
| `PlayStats.TiredMinPlays` | `ND_PLAYSTATS_TIREDMINPLAYS` | `5` | 听完几次算曾经喜欢 |
| `PlayStats.TiredMinSkips` | `ND_PLAYSTATS_TIREDMINSKIPS` | `3` | 最近切几次算听烦了。看最近“这个数加 2”次播放 |
| `PlayStats.SkipRunLength` | `ND_PLAYSTATS_SKIPRUNLENGTH` | `4` | 连着切几首算在找歌。`0` 表示不管 |
| `PlayStats.RestDays` | `ND_PLAYSTATS_RESTDAYS` | `30` | 听烦了歇几天 |
| `PlayStats.ReviewDays` | `ND_PLAYSTATS_REVIEWDAYS` | `7` | 最近几天切过的歌都列进待处理 |
| `PlayStats.RepeatMinPlays` | `ND_PLAYSTATS_REPEATMINPLAYS` | `3` | 听完几次算反复听 |

部署时注意：

- 上传和删除公共歌曲需要服务端能写音乐目录。Docker 里挂成只读（`:ro`）的要去掉。
- Docker 里音乐目录和数据目录要在同一个挂载下。分开挂载时 Linux 不允许跨挂载点建硬链接，
  即使是同一块硬盘，“只存一份”也会退回成各存一份，日志里只有一条调试信息。
- 前面有反向代理时，放宽它的请求体大小限制，例如 Nginx 的 `client_max_body_size`，默认只有 1 MB。

## 接口

都在原生 API 下，用 `POST /auth/login` 拿到的令牌，放在请求头 `X-ND-Authorization: Bearer <token>`。
出错时返回 `{"error": "原因"}`。

| 接口 | 用途 |
|---|---|
| `GET /api/mylibrary` | 能看到的库：`[{id, name, personal, mine}]` |
| `POST /api/upload?target=personal` | 上传到个人库，`multipart/form-data`，文件字段名 `file` |
| `POST /api/upload?target=public&libraryId=1` | 上传到公共库，`libraryId` 可省略 |
| `GET /api/upload?offset=0&limit=100` | 我的上传。有 `songId` 表示已入库，有 `error` 表示失败，都没有表示处理中 |
| `GET /api/song/{id}/access` | 我能对这首歌做什么：`{canEdit, canDelete}` |
| `PUT /api/song/{id}/tags` | 改信息，字段都可省略：`title artist album albumArtist genre year trackNumber discNumber fileName` |
| `GET /api/files?libraryId=1&path=a/b` | 目录内容：`{libraryId, path, canManage, entries: [{name, path, kind, size, modifiedAt, canEdit, canDelete, song}]}`。`kind` 是 `folder`、`song`、`other`。路径都相对于音乐库，空表示最上层 |
| `PUT /api/files` | 改名：`{"libraryId": 1, "path": "a/b.mp3", "name": "c"}` |
| `POST /api/files/folder` | 新建文件夹：`{"libraryId": 1, "path": "a", "name": "c"}` |
| `POST /api/files/move` | 移动：`{"libraryId": 1, "paths": [...], "to": "a"}` |
| `POST /api/files/delete` | 移到回收站：`{"libraryId": 1, "paths": [...]}` |
| `POST /api/trash` | 移到回收站：`{"songIds": [...]}` |
| `GET /api/trash` | 回收站内容 |
| `POST /api/trash/{id}/restore` | 恢复 |
| `DELETE /api/trash/{id}`、`DELETE /api/trash` | 彻底删除一项、清空 |
| `GET /api/label` | 我的标签：`[{name, songCount}]` |
| `GET /api/label/songs?name=x` | 某个标签下的歌 |
| `GET /api/song/{id}/labels` | 某首歌的标签 |
| `POST /api/label` | 加减歌曲：`{"name": "x", "add": [...], "remove": [...]}` |
| `PUT /api/label` | 改名：`{"name": "a", "newName": "b"}` |
| `DELETE /api/label?name=x` | 删除标签，不删歌 |
| `POST /api/playevent` | 上报播放：`{"client": "Flint", "events": [{id, songId, startedAt, playedMs, ended, skipped}]}`。`id` 由客户端生成，重复发送只记一次，所以离线时可以攒着 |
| `GET /api/playstats/review` | 待处理的歌，刚切的在前：`[{guess, completions, earlierPlays, skips, skipDays, lastSkippedAt, song}]`。`guess` 是 `disliked`、`tired`、`unsure` 或空（只是最近切过）。可选 `utcOffset` |
| `GET /api/verdict` | 我标过的歌：`[{verdict, createdAt, restUntil, song}]` |
| `PUT /api/verdict` | 标记：`{"songIds": [...], "verdict": "disliked"}`，可用 `disliked`、`tired`、`kept`，空表示取消 |
| `GET /api/playstats` | 汇总，`review` 是待处理的数量。可选 `from`、`to`（毫秒时间戳）、`utcOffset`（时区偏移，分钟） |
| `GET /api/playstats/songs?kind=repeated` | 某一类的歌：`repeated`、`neverFinished`、`skipped`。可用 `minPlays` 临时改标准 |

## 测试与构建

- 推到 `master` 或开 PR 时，Actions 跑 Linux 和 Windows 的全部测试，再编译 12 个平台。只改文档不触发。
- 安装包和发布包只在推送 `v` 开头的标签时生成，因为它们需要版本号。
- Docker 镜像（amd64、arm64）发布到 `ghcr.io/ximo163/navidrome-fix`：推到 `master` 更新 `develop`，
  推 `v` 标签另发对应版本号。PR 只构建和测试镜像，不发布。发布前由 `release/smoke-test-image.sh`
  启动镜像，并确认同一首歌传到两个库只占一份空间。
- 镜像缓存放在同一个包的 `buildcache-*` 标签里，只存最终镜像的各层。没有它，每次构建都会重装 ffmpeg，
  生成新的一层，服务器每次升级都要重新下载。代价是 ffmpeg 等只在基础镜像 `alpine:3.22` 更新
  或改动 Dockerfile 里那一步时才会更新。
- `core/songs` 的测试用真实的数据库、扫描器和音频文件，不用模拟对象。
- 端到端测试在 Flint 仓：它的 CI 会编译本仓并在模拟器上操作。

## 踩过的坑

- **从 Windows 导入上游代码会丢东西**：脚本的可执行位、符号链接，以及上游有跟踪但被 `.gitignore` 挡住的文件。
  本仓刚建时因此所有测试必挂。以后同步上游要用 git 合并，不要复制文件再 `git add`。
- **数据库忙时 SQLite 可能立刻报错，不等 15 秒的超时**。扫描在后台写库时，恢复歌曲曾因此失败（Windows CI 上偶发）。
  `core/songs` 里的写入一律走 `withTx`，忙就重试，最多等 10 秒；后台的用 `WithTxRetry`。
- **编译需要 cgo**，因为依赖 SQLite。没装 gcc 的 Windows 上编不过，但可以用 `go vet -overlay` 换掉那几个文件，只做类型检查。
- **整库重扫时，没改过的歌也会重新导入**，所以判断“旧专辑还有没有歌”时要把同一批里的也算上。漏掉它会弄丢收藏。
