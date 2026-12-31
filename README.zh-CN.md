<p align="center">
  <a href="README.md">English</a> | <strong>简体中文</strong>
</p>

# APM Community

用 [APM](https://github.com/Frees0u1/apm)（AI 编程智能体的项目经理）开发的项目合集。这里每个 demo 都由 APM 智能体完成规划、开发、评审和验证，再由维护者批准合入。

## Demo 合集

| Demo | 技术栈 | 内容 |
|---|---|---|
| [APM 官网首页](demos/apm-homepage) | Python、Jinja2、静态 HTML/CSS | keynote 风格的 APM 官网：每屏一个巨字一句话，中英双语，由一份内容文件生成 |
| [Voiceover Studio](demos/voiceover-studio) | Go、net/http、htmx | 单个二进制的本地配音工具（当前为骨架：服务、配置、provider 桩） |
| [thumbnails](demos/thumbnails) | TypeScript、Bun、sharp | 命令行工具与本地拖拽网页：把图片转成 WebP 缩略图，上传到图床，输出可贴进文档、Issue、PR 或博客的 Markdown |
| [design-draft-host](demos/design-draft-host) | Go、net/http | 托管设计稿及其各个版本（含存储、安全解包、管理监听，以及带画廊和预览的只读查看监听）：每次上传都先检查，再原样保存 |

更多 demo 陆续加入。每个 demo 是 [`demos/`](demos) 下的一个目录，自带 README。

## 运行 demo

Python demo 需要 [uv](https://docs.astral.sh/uv/)。thumbnails demo 需要 [Bun](https://bun.sh)。

```sh
uv sync --all-packages
uv run pytest
uv run apm-homepage        # 输出到 demos/apm-homepage/dist/
```

## 参与贡献

新增 demo 请看 [Contributing](CONTRIBUTING.md)。智能体读 [AGENTS.md](AGENTS.md)。

## 许可

[MIT](LICENSE)
