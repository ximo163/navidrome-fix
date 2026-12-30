# 用户自己管理歌曲（本仓在上游 Navidrome 之上新增的功能）

配套安卓客户端是 [Flint](https://github.com/ximo163/Flint)。接口都在原生 API 下（`/api/...`），
用 `POST /auth/login` 拿到的令牌，放在请求头 `X-ND-Authorization: Bearer <token>`。
其他 Navidrome / Subsonic 客户端不受影响。

## 音乐库与权限

| | 公共库 | 个人库 |
|---|---|---|
| 是什么 | 原有的音乐库 | 每个用户一个，第一次上传时自动创建 |
| 谁能看到 | 被授权的用户 | 本人和管理员 |
| 谁能修改 | 管理员、上传者 | 本人和管理员 |
| 谁能删除 | 只有管理员 | 本人和管理员 |

管理员能看到所有个人库，这是 Navidrome 的既有规则。客户端可以按 `library_id` 只显示公共库和自己的库。

## 同一个文件只存一份

按内容（SHA-256）判断，不看文件名：

- 同一个库里已经有：不再保存，直接返回已有的那首歌。
- 别的库里已经有：用硬链接共享磁盘空间，每个库各有自己的记录，互不影响。
- 修改标签时先改副本再替换，所以不会改到别人的那一份。

硬链接要求在同一个磁盘分区。公共库和数据目录不在同一分区时会各存一份。

## 改名后，别人的收藏不会丢

收藏、评分、歌单、播放记录都认歌曲的 ID，不认文件名。服务端改名时，磁盘和数据库一起改，ID 不变。

只改一首歌的专辑名时，大家对原专辑的收藏留在原专辑（只要它还有别的歌）；整张专辑一起改名时，收藏跟着走。

## 回收站

删除的文件按原目录结构移到 `<数据目录>/trash/<音乐库名>/...`。在回收站期间，大家的收藏和歌单都保留，恢复后原样回来。
原位置被新文件占用时，恢复的文件名后面加 ` (2)`。彻底删除后无法找回。

> 删除和上传公共歌曲需要服务端能写音乐目录。Docker 里如果音乐目录挂的是只读（`:ro`），要去掉。

## 播放分析

只统计客户端上报的播放（目前是 Flint）。网页端和其他客户端不上报跳过，不计入。

| 名称 | 含义 |
|---|---|
| 听完 | 播放到结尾，或听了 90% 以上 |
| 跳过 | 没听完就切到别的歌 |
| `repeated` 反复听 | 听完 3 次以上 |
| `neverFinished` 从没听完 | 播放过，但一次都没听完 |
| `skipped` 常跳过 | 被跳过的歌，次数多的在前 |
| `disliked` 可能不喜欢 | 跳过 3 次以上，且占播放次数 60% 以上；已收藏或评分 4 星以上的不算 |

上报的播放也计入 Navidrome 原有的播放次数和 Last.fm，规则与原来一致（听过一半或 4 分钟）。

## 配置

| 配置项 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `Upload.Enabled` | `ND_UPLOAD_ENABLED` | `true` | 是否允许上传 |
| `Upload.MaxFileSize` | `ND_UPLOAD_MAXFILESIZE` | `1GB` | 单个文件上限 |
| `Upload.PublicLibraryID` | `ND_UPLOAD_PUBLICLIBRARYID` | `1` | 公共上传默认进哪个库 |
| `Upload.PersonalFolder` | `ND_UPLOAD_PERSONALFOLDER` | `<数据目录>/personal` | 个人库放在哪 |
| `Trash.Folder` | `ND_TRASH_FOLDER` | `<数据目录>/trash` | 回收站放在哪 |
| `PlayStats.CompletedPercent` | `ND_PLAYSTATS_COMPLETEDPERCENT` | `90` | 听到百分之几算听完 |
| `PlayStats.DislikeMinSkips` | `ND_PLAYSTATS_DISLIKEMINSKIPS` | `3` | 至少跳过几次才算不喜欢 |
| `PlayStats.DislikeSkipPercent` | `ND_PLAYSTATS_DISLIKESKIPPERCENT` | `60` | 跳过占播放次数的百分比 |
| `PlayStats.RepeatMinPlays` | `ND_PLAYSTATS_REPEATMINPLAYS` | `3` | 听完几次算反复听 |

## 接口

出错时返回 `{"error": "原因"}`。

| 接口 | 用途 |
|---|---|
| `GET /api/mylibrary` | 能看到的库：`[{id, name, personal, mine}]` |
| `POST /api/upload?target=personal` | 上传到个人库，`multipart/form-data`，文件字段名 `file` |
| `POST /api/upload?target=public&libraryId=1` | 上传到公共库，`libraryId` 可省略 |
| `GET /api/upload?offset=0&limit=100` | 我的上传。有 `songId` 表示已入库，有 `error` 表示失败，都没有表示处理中 |
| `GET /api/song/{id}/access` | 我能对这首歌做什么：`{canEdit, canDelete}` |
| `PUT /api/song/{id}/tags` | 改歌曲信息，字段都可省略：`title artist album albumArtist genre year trackNumber discNumber fileName` |
| `POST /api/trash` | 移到回收站：`{"songIds": [...]}` |
| `GET /api/trash` | 回收站内容 |
| `POST /api/trash/{id}/restore` | 恢复 |
| `DELETE /api/trash/{id}`、`DELETE /api/trash` | 彻底删除一项、清空 |
| `GET /api/label` | 我的标签：`[{name, songCount}]` |
| `GET /api/label/songs?name=x` | 某个标签下的歌 |
| `GET /api/song/{id}/labels` | 某首歌的标签 |
| `POST /api/label` | 加减歌曲：`{"name": "x", "add": [...], "remove": [...]}` |
| `PUT /api/label` | 改名，目标已存在时合并：`{"name": "a", "newName": "b"}` |
| `DELETE /api/label?name=x` | 删除标签（不删歌） |
| `POST /api/playevent` | 上报播放：`{"client": "Flint", "events": [{id, songId, startedAt, playedMs, ended, skipped}]}`。`id` 由客户端生成，重复发送只记一次，所以离线时可以攒着 |
| `GET /api/playstats` | 汇总。可选 `from`、`to`（毫秒时间戳）、`utcOffset`（时区偏移，分钟） |
| `GET /api/playstats/songs?kind=disliked` | 某一类的歌曲列表。还可用 `minSkips`、`skipPercent`、`minPlays` 临时改判定标准 |
