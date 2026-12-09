# 微传助手 · 开源版（weichuan-chat）

一个打开就能用的局域网聊天室：单文件程序，双击即跑，浏览器访问就能聊。

## 功能

- 💬 公共群聊：文字、图片（多图）、文件，@ 提及
- 🌐 朋友圈：发布图文动态、点赞、评论、删除（只能删自己的）
- 🎨 名字 + 头像颜色自定义（随时可改）
- 📱 手机 / 电脑都能用（响应式界面）
- 🛡 基础安全：路径穿越防护、XSS 防护、单 IP 发消息限速、上传 32MB 上限

## 打开就能用

1. 下载 `weichuan-chat.exe`（Releases 页面）
2. 双击运行，黑框里会显示两个地址：
   - `http://127.0.0.1:8000` —— 本机
   - `http://192.168.x.x:8000` —— 局域网（发给同一 WiFi 的朋友）
3. 手机 / 电脑浏览器打开上面的地址就能聊

聊天记录自动存在 exe 同目录的 `data\` 文件夹里，删掉就重置。

## 自己编译

```bash
go build -trimpath -ldflags "-s -w" -o weichuan-chat.exe .
```

（Go 1.21+，零第三方依赖）

## 接口

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/messages?since=N` | 拉取 id > N 的消息 |
| POST | `/api/message` | 发消息 `{name,color,text,images[]}` |
| POST | `/api/upload` | 上传文件（multipart，字段名 file） |
| GET | `/api/moments` | 朋友圈列表 |
| POST | `/api/moment` | 发动态 `{name,color,text,images[]}` |
| POST | `/api/moment/like` | 点赞/取消 `{id,name}` |
| POST | `/api/moment/comment` | 评论 `{id,name,text}` |
| POST | `/api/moment/del` | 删动态（仅本人）`{id,name}` |
| POST | `/api/name/check` | 名字校验 `{name}` |

## 说明

这是微传助手的**开源公开版**：界面、群聊、朋友圈等公开功能与正式版一致。
正式版独有的能力（端到端加密私聊、身份密钥、服主体系、数据落盘加密等）不在此仓库，本版数据为明文存储，请勿存放敏感信息。

## License

MIT
