# fixture-gbe-2026_09_27 — 测试夹具，不是真实 GBE 二进制

本目录是 **crew-compat 安装器的测试夹具**，模拟上游 [gbe_fork](https://github.com/Detanup01/gbe_fork)
`release-2026_09_27` 解压后的 `release/` 目录布局，外加一个 `gbe.json` 描述文件（`gbe.json`
的 `from` 路径以本目录为根，指向 `release/...`）。

- 目录内所有 `*.dll` / `*.exe` / `fonts/*.ttf` 都是**纯文本占位文件**，不是可执行文件，
  不包含任何 Goldberg Emulator 或 gbe_fork 的代码，**不应用于真实游戏**。
- 真实安装需要从 gbe_fork 官方 release 解压真实载荷。`--gbe-dir` 可直接指向解压出的
  `release/` 目录（无 `gbe.json` 时安装器按 `regular/x64/...` 与
  `steamclient_experimental/...` 默认映射），也可指向带 `gbe.json` 的自定义目录。
  `gbe.json` 字段说明见 `docs/GBE_COMPAT.md`。
- `gbe.json` 中 `"fixture": true` 且 `source` 含 `fixture` 字样，`crew-compat` 会把
  `state.json` 的 `gbeSource` 记为 `fixture`。

布局：

```
gbe.json                              # 描述文件（fixture）
fonts/CrewCJKFixture.ttf              # 假字体（占位文本）
release/
  regular/x64/steam_api64.dll         # regular 模式 x64 模拟器 DLL（假）
  regular/x86/steam_api.dll           # regular 模式 x86（可选，假）
  steamclient_experimental/
    steamclient.dll / steamclient64.dll
    GameOverlayRenderer.dll / GameOverlayRenderer64.dll
    steamclient_loader_x64.exe / steamclient_loader_x86.exe
    extra_dlls/steamclient_extra_x64.dll / steamclient_extra_x86.dll
```

删除 `gbe.json` 后把 `--gbe-dir` 指向本目录下的 `release/`，即可测试无 `gbe.json` 的默认映射
（测试里就是这样做的）。

`gbe.json` 的字段与安装器行为见 `docs/GBE_COMPAT.md`。
