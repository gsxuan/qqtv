# 第三方组件许可与致谢

本项目在部分功能中使用或参考了以下第三方项目与数据。各自版权与许可归原作者所有，使用时请遵守对应协议。

## 直接随仓库分发的代码与数据

| 组件 | 版本 / 位置 | 许可 | 版权与来源 |
| --- | --- | --- | --- |
| hls.js | 1.6.13，`internal/app/web/vendor/hls-1.6.13.min.js` | Apache-2.0 | Copyright (c) 2017 Dailymotion；完整许可文本见 `internal/app/web/vendor/hls-1.6.13.LICENSE.txt`，为未修改的官方 dist 文件 |
| go-qrcode | `github.com/skip2/go-qrcode` | MIT | https://github.com/skip2/go-qrcode ，用于生成 Quark 登录二维码 |
| pinyin-data | 派生数据，`pinyin_data.go` | MIT | Copyright (c) 2016 mozillazg；https://github.com/mozillazg/pinyin-data （去除声调、多音字取首个读音） |
| VipVideo | 站点目录与默认解析线路数据 | MIT | https://github.com/iodefog/VipVideo ，见 `vip_defaults.json` |

## 通过包管理器安装的依赖（仓库不含其源码）

`internal/app/tools/xptv-runner/package.json` 中的运行时依赖均为 MIT 许可，执行 `npm install` 时按其各自许可获取：

- cheerio (MIT)
- crypto-js (MIT)
- esbuild (MIT)
- iconv-lite (MIT)
- jsencrypt (MIT)

Go 模块依赖见 `go.mod` / `go.sum`（`github.com/skip2/go-qrcode`，MIT）。

## 仅引用地址的社区源清单

`internal/app/default_skills/xptx-github.json` 等文件仅保存了公开源的 URL 与名称，不包含其代码拷贝；相关项目的版权与许可归各自作者所有，包括：

- hanzhenya/xptv-sources、bpcllc110/xptv、qs858053851-wq/xptv-extensions
- Lightconer/tvbox-ysc-config、jinenge/tvbox、gaotianliuyun/gao
- 以及 `internal/app/default_skills/live-public.json` 中引用的公开直播源与图标资源

## 使用声明

本项目仅做入口聚合与公开接口调用，不破解、不绕过鉴权、不托管任何影视资源。请仅对你有权访问的内容源使用，并遵守所在地区法律法规与内容版权规定。
