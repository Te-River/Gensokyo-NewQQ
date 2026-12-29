# webui/dist 内置（vendored）第三方依赖

零构建：前端文件全部直接入库，`go:embed` 直接吃 dist，无 npm / 无构建步骤。
本文件记录内置第三方代码的来源与校验值。

## vue.esm-browser.prod.js

- 版本：vue@3.5.48（npm 包内 `dist/vue.esm-browser.prod.js`）
- 说明：Vue 3 生产构建，**含模板编译器**（页面组件用模板字符串，必须要编译器）
- 下载来源：`https://registry.npmmirror.com/vue/3.5.48/files/dist/vue.esm-browser.prod.js`
  （npmmirror 为 npm 官方 registry 镜像，内容与 npmjs/unpkg 同源；本网络下 unpkg / jsdelivr 直连不可达，故走镜像，sha256 可自证）
- SHA256：`59a2317be17c990747e0c954a739b7c151eea614cfd6860cfb6aa99689904e0f`
- 原始大小：179287 字节
- 许可：MIT（Vue 团队）

## js-yaml.esm.js

- 版本：js-yaml@4.1.0（npm 包内 `dist/js-yaml.mjs`）
- 说明：配置页图形模式用 `load` 只读解析 config.yml（不做 dump）；
  落盘改名为 `.js` 是必须的——后端 `getContentType` 只对 `.js` 回
  `application/javascript`，`.mjs` 会落到 `text/plain`，浏览器拒绝加载模块
- 下载来源：`https://registry.npmmirror.com/js-yaml/4.1.0/files/dist/js-yaml.mjs`
- SHA256：`16f210b939b359b6ec8dde581eb62c157185711dc7b719b33779c43db5c31a91`
- 原始大小：107533 字节（gzip 25660 字节）
- 许可：MIT（js-yaml 团队）