#!/usr/bin/env python3
"""生成 PhotoBeam 下载页（中英双语，两个静态页面）。

用法：
    python tools/gen-download-page.py \
        --version 1.2.6 \
        --exe .site/photobeam/PhotoBeam.exe \
        --apk .site/photobeam/PhotoBeam.apk \
        --out .site/photobeam \
        --cert fc1596ed...（APK 签名证书 SHA-256，可用 --cert 覆盖）

做两件事：
  1. 从中英模板生成 index.html（中文）与 en/index.html（英文）；
  2. 自动算文件大小与 SHA-256 填进去，避免手抄出错。

为什么不做 JS 切换语言：下载页要能在微信内置浏览器、无 JS 环境下打开，
两个静态页最稳；两份文案都由本脚本生成，不会漂移。
"""

import argparse
import hashlib
import os
import sys
from datetime import date

CSS = """
:root{
  --bg:#f7f8fa; --card:#fff; --fg:#1a1c1f; --muted:#5f6673; --line:#e3e6ec;
  --accent:#1f6feb; --accent-fg:#fff; --warn:#8a5a00; --warnbg:#fff7e6;
}
@media (prefers-color-scheme: dark){
  :root{ --bg:#101214; --card:#181b1f; --fg:#e9ecf1; --muted:#9aa2b1; --line:#2a2f36;
         --accent:#4c8dff; --warn:#f0c674; --warnbg:#2a2213; }
}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);
     font:16px/1.7 -apple-system,"Segoe UI",system-ui,"Microsoft YaHei",sans-serif;}
main{max-width:860px;margin:0 auto;padding:40px 20px 80px}
header{display:flex;align-items:center;gap:14px;margin-bottom:6px}
header img{width:52px;height:52px;border-radius:12px}
header .lang{margin-left:auto;font-size:14px}
header .lang a{color:var(--accent);text-decoration:none;border:1px solid var(--line);
  padding:4px 10px;border-radius:8px}
h1{font-size:28px;margin:0;letter-spacing:.5px}
.tag{color:var(--muted);margin:2px 0 26px}
h2{font-size:19px;margin:38px 0 12px;padding-bottom:8px;border-bottom:1px solid var(--line)}
p,li{color:var(--fg)}
.muted{color:var(--muted)}
.cards{display:grid;grid-template-columns:1fr 1fr;gap:16px}
@media(max-width:640px){.cards{grid-template-columns:1fr}}
.card{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:18px}
.card h3{margin:0 0 4px;font-size:17px}
.card .meta{color:var(--muted);font-size:13px;margin-bottom:14px}
.btn{display:block;text-align:center;background:var(--accent);color:var(--accent-fg);
     text-decoration:none;font-weight:600;padding:11px 14px;border-radius:10px}
.btn.secondary{background:transparent;color:var(--fg);border:1px solid var(--line);font-weight:500}
.btn+.btn{margin-top:8px}
code,pre{font-family:ui-monospace,Consolas,"Cascadia Mono",monospace;font-size:13px}
pre{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px;
    overflow:auto;margin:8px 0 0}
details{margin-top:10px}
summary{cursor:pointer;color:var(--accent)}
.note{background:var(--warnbg);border:1px solid var(--line);border-left:3px solid var(--warn);
      border-radius:8px;padding:10px 14px;margin:14px 0}
.note b{color:var(--warn)}
ul{padding-left:22px;margin:8px 0}
.shots{display:flex;gap:12px;flex-wrap:wrap;margin-top:10px}
.shots img{max-width:100%;border:1px solid var(--line);border-radius:10px}
footer{margin-top:56px;padding-top:18px;border-top:1px solid var(--line);
       color:var(--muted);font-size:14px}
footer a{color:var(--accent);text-decoration:none;margin-right:16px}
table{border-collapse:collapse;width:100%;font-size:14px}
td{padding:6px 0;border-bottom:1px solid var(--line);vertical-align:top}
td:first-child{color:var(--muted);width:132px}
"""

PAGE = """<!DOCTYPE html>
<html lang="{lang}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{title}</title>
<meta name="description" content="{desc}">
<meta property="og:title" content="{og_title}">
<meta property="og:description" content="{og_desc}">
<link rel="icon" href="{root}icon.png">
<link rel="alternate" hreflang="zh-CN" href="https://jinduan.net/photobeam/">
<link rel="alternate" hreflang="en" href="https://jinduan.net/photobeam/en/">
<style>{css}</style>
</head>
<body>
<main>
  <header>
    <img src="{root}icon.png" alt="PhotoBeam">
    <h1>PhotoBeam</h1>
    <div class="lang"><a href="{switch_href}">{switch_label}</a></div>
  </header>
  <p class="tag">{tagline}</p>

  <div class="cards">
    <div class="card">
      <h3>{win_h}</h3>
      <div class="meta">{win_meta}</div>
      <a class="btn" href="{root}PhotoBeam.exe" download>{win_btn}</a>
      <a class="btn secondary" href="https://github.com/weifeng-work/photobeam/releases/latest" target="_blank" rel="noopener">{mirror_btn}</a>
      <div class="muted" style="font-size:13px;margin-top:10px">{win_req}</div>
    </div>
    <div class="card">
      <h3>{apk_h}</h3>
      <div class="meta">{apk_meta}</div>
      <a class="btn" href="{root}PhotoBeam.apk" download>{apk_btn}</a>
      <a class="btn secondary" href="https://github.com/weifeng-work/photobeam/releases/latest" target="_blank" rel="noopener">{mirror_btn}</a>
      <div class="muted" style="font-size:13px;margin-top:10px">{apk_req}</div>
    </div>
  </div>

  <div class="note">{note}</div>

  <h2>{what_h}</h2>
  <table>
{what_rows}
  </table>

  <h2>{install_h}</h2>
{install_ps}

  <h2>{verify_h}</h2>
  <p class="muted">{verify_p}</p>
  <pre>SHA-256
PhotoBeam.exe  {exe_sha}
PhotoBeam.apk  {apk_sha}</pre>
  <p class="muted" style="margin-top:10px">{cert_p}</p>
  <pre>{cert}</pre>
  <p class="muted">{verify_cmd}</p>

  <h2>{shots_h}</h2>
  <div class="shots">
    <img src="{root}shot-panel.png" alt="{shots_panel_alt}">
  </div>
  <div class="shots">
    <img src="{root}shot-phone.jpg" alt="{shots_phone_alt}" style="max-width:320px">
    <img src="{root}shot-popup.png" alt="{shots_popup_alt}" style="max-width:320px">
  </div>

  <h2>{faq_h}</h2>
{faq_html}

  <footer>
    <a href="https://github.com/weifeng-work/photobeam" target="_blank" rel="noopener">{f_repo}</a>
    <a href="https://github.com/weifeng-work/photobeam/issues" target="_blank" rel="noopener">{f_issues}</a>
    <a href="https://jinduan.net/">{f_home}</a>
    <div style="margin-top:10px">{f_line}</div>
  </footer>
</main>
</body>
</html>
"""

ZH = {
    "lang": "zh-CN",
    "title": "PhotoBeam 下载 · 手机截图一键进电脑剪贴板",
    "desc": "PhotoBeam：手机截图 / 图片 → 局域网 → Windows 剪贴板。数据不出局域网，不经过任何云。Windows 与 Android 下载。",
    "og_title": "PhotoBeam 下载",
    "og_desc": "手机截图 → 局域网 → 电脑剪贴板。数据不出局域网，不经过任何云。",
    "switch_href": "en/",
    "switch_label": "English",
    "tagline": "手机截图 / 图片 → 局域网 → 电脑剪贴板。<b>数据不出局域网，不经过任何云。</b>",
    "win_h": "Windows 电脑端",
    "win_meta": "PhotoBeam.exe · 单文件免安装 · {exe_size} · {rel_date}",
    "win_btn": "下载 PhotoBeam.exe",
    "mirror_btn": "GitHub Release（镜像）",
    "win_req": "Windows 10 / 11 · x64",
    "apk_h": "Android 手机端",
    "apk_meta": "PhotoBeam.apk · 已签名 · {apk_size} · {rel_date}",
    "apk_btn": "下载 PhotoBeam.apk",
    "apk_req": "Android 13 及以上",
    "note": "<b>电脑端没有代码签名证书</b>，所以 Windows 首次运行会弹 SmartScreen："
            "「Windows 已保护你的电脑 · 未知发布者」。这不是报错，点 "
            "<b>「更多信息」→「仍要运行」</b> 即可。源码完全公开，可自行审计或在 GitHub 上按同一份源码构建。",
    "what_h": "它做什么",
    "what_rows": """
    <tr><td>接收</td><td>手机上截图或新存的图片，自动同步到电脑，<b>并写入系统剪贴板</b> —— 直接在微信/文档里 Ctrl+V</td></tr>
    <tr><td>连接</td><td>手机与电脑在同一 WiFi 下自动发现；配对时两端显示同一组 6 位数字，你核对一致才建立信任</td></tr>
    <tr><td>隐私</td><td>不注册账号、不联网、无遥测；照片只在你家局域网内直连传输</td></tr>
    <tr><td>断网</td><td>电脑没开或断网时，图片留在手机队列里，恢复连接后按拍摄顺序自动补传</td></tr>""",
    "install_h": "安装",
    "install_ps": """  <p><b>Windows</b>：双击 <code>PhotoBeam.exe</code> → 允许 UAC（用于添加防火墙入站规则）→ 屏幕右下角托盘出现 <b>P</b> 图标。
  右键托盘图标有「状态面板」「配对新设备」「打开接收文件夹」等。</p>
  <p><b>Android</b>：安装 <code>PhotoBeam.apk</code>（首次需允许「安装未知应用」）→ 打开 App → 按界面指引点「配对电脑」。</p>
  <p><b>配对</b>：先在电脑托盘点「配对新设备」，再在手机上点「配对电脑」；两端会显示 6 位数字，
  一致才点确认。屏幕上如果同时在跑别的 PhotoBeam 电脑，认准自己的电脑名。</p>""",
    "verify_h": "完整性校验",
    "verify_p": "下载后可核对，确认文件没有被中途篡改。",
    "cert_p": "APK 签名证书 SHA-256 指纹（应与系统「应用信息」里看到的一致）：",
    "verify_cmd": "Windows 校验：<code>certutil -hashfile PhotoBeam.exe SHA256</code>；"
                  "Linux/macOS：<code>shasum -a 256 PhotoBeam.apk</code>",
    "shots_h": "截图",
    "shots_panel_alt": "PC 状态面板",
    "shots_phone_alt": "手机端界面",
    "shots_popup_alt": "电脑端弹窗",
    "faq_h": "常见问题",
    "faq_html": """  <details><summary>手机连不上电脑 / 一直在「未连接」</summary>
    <ul>
      <li>两台设备是否<b>同一个 WiFi</b>？（手机走流量、电脑插网线到另一个网段都不行）</li>
      <li>电脑托盘里 PhotoBeam 是否在跑？</li>
      <li>防火墙是否放行？托盘右键 →「修复防火墙规则」（需要点一次 UAC）。</li>
      <li>公司/学校网络常开启 AP 隔离，设备之间禁止互访 —— 只能在自家路由器下用。</li>
    </ul>
  </details>
  <details><summary>换了 WiFi 之后不同步了</summary>
    <p>配对是和当时的网络绑定的。手机切到别的 WiFi 时，App 会提示「当前 WiFi 与配对时不同」并暂停发送，
    切回原网络即恢复；确实要换网，在电脑上「重新配对」一次。</p>
  </details>
  <details><summary>会不会把以前的照片全传一遍？</summary>
    <p>不会。同步目录可以在手机上勾选，默认只同步你选中的相册；补传也只会传你主动勾选的那些。
    电脑端按「设备 + 内容哈希」去重，重复投递不会产生两份文件。</p>
  </details>
  <details><summary>支持 macOS / Linux / iPhone 吗？</summary>
    <p>目前只做 Windows 接收端 + Android 发送端。iPhone 没有对应实现。</p>
  </details>""",
    "f_repo": "GitHub 仓库",
    "f_issues": "反馈 / 提 Issue",
    "f_home": "返回主页",
    "f_line": "PhotoBeam v{version} · 源码公开 · 数据不出局域网",
}

EN = {
    "lang": "en",
    "title": "PhotoBeam — Phone screenshots straight into your PC clipboard",
    "desc": "PhotoBeam: phone screenshots and images → your local network → Windows clipboard. "
            "Nothing leaves your LAN, no cloud involved. Downloads for Windows and Android.",
    "og_title": "PhotoBeam downloads",
    "og_desc": "Phone screenshots → LAN → PC clipboard. Nothing leaves your local network.",
    "switch_href": "../",
    "switch_label": "中文",
    "tagline": "Phone screenshots and images → your local network → your PC clipboard. "
               "<b>Nothing leaves your LAN. No cloud.</b>",
    "win_h": "Windows (receiver)",
    "win_meta": "PhotoBeam.exe · single portable file · {exe_size} · {rel_date}",
    "win_btn": "Download PhotoBeam.exe",
    "mirror_btn": "GitHub Release (mirror)",
    "win_req": "Windows 10 / 11 · 64-bit",
    "apk_h": "Android (sender)",
    "apk_meta": "PhotoBeam.apk · signed · {apk_size} · {rel_date}",
    "apk_btn": "Download PhotoBeam.apk",
    "apk_req": "Android 13 or newer",
    "note": "<b>The Windows executable is not code-signed</b>, so SmartScreen will warn you the first time: "
            "“Windows protected your PC — Unknown publisher”. This is not an error: click "
            "<b>More info → Run anyway</b>. The source is public — audit it, or build it yourself from GitHub.",
    "what_h": "What it does",
    "what_rows": """
    <tr><td>Receive</td><td>New screenshots and saved images on your phone are pushed to the PC and <b>written to the system clipboard</b> — just hit Ctrl+V in WeChat or your editor.</td></tr>
    <tr><td>Connect</td><td>Phone and PC discover each other on the same Wi-Fi. Pairing shows the same 6-digit code on both screens; trust is established only after you confirm they match.</td></tr>
    <tr><td>Privacy</td><td>No account, no internet access, no telemetry. Photos travel directly over your own LAN.</td></tr>
    <tr><td>Offline</td><td>If the PC is off or the network drops, images stay in a queue on the phone and are re-sent in capture order once the PC is back.</td></tr>""",
    "install_h": "Install",
    "install_ps": """  <p><b>Windows</b>: double-click <code>PhotoBeam.exe</code> → accept the UAC prompt (it adds inbound firewall rules) → a <b>P</b> icon appears in the notification area.
  Right-click it for “Status panel”, “Pair new device”, “Open receive folder”, and more.</p>
  <p><b>Android</b>: install <code>PhotoBeam.apk</code> (allow “Install unknown apps” the first time) → open the app → follow the on-screen “Pair with PC” step.</p>
  <p><b>Pairing</b>: click “Pair new device” in the Windows tray first, then tap “Pair with PC” on the phone.
  Both ends show the same 6-digit code — confirm only if they match. If another PhotoBeam PC is running on the same network, check the computer name shown on the phone.</p>""",
    "verify_h": "Verify the download",
    "verify_p": "Check the hashes below to confirm the files were not altered in transit.",
    "cert_p": "APK signing certificate SHA-256 (should match the one shown in Android’s app info):",
    "verify_cmd": "Windows: <code>certutil -hashfile PhotoBeam.exe SHA256</code> · "
                  "Linux/macOS: <code>shasum -a 256 PhotoBeam.apk</code>",
    "shots_h": "Screenshots",
    "shots_panel_alt": "PC status panel",
    "shots_phone_alt": "Android app",
    "shots_popup_alt": "Desktop notification",
    "faq_h": "FAQ",
    "faq_html": """  <details><summary>The phone cannot find the PC / it stays “not connected”</summary>
    <ul>
      <li>Are both devices on the <b>same Wi-Fi</b>? Mobile data, or a PC wired to a different subnet, will not work.</li>
      <li>Is PhotoBeam actually running in the Windows tray?</li>
      <li>Is the firewall blocking it? Tray → “Fix firewall rules” (needs one UAC prompt).</li>
      <li>Corporate/school networks often enable AP isolation, which blocks device-to-device traffic. Use it on your own router.</li>
    </ul>
  </details>
  <details><summary>It stopped syncing after I changed Wi-Fi</summary>
    <p>Pairing is bound to the network it was created on. When the phone joins a different Wi-Fi, the app says
    “current Wi-Fi differs from pairing” and pauses sending; switching back resumes it. If you really need to move
    networks, pair again from the Windows tray.</p>
  </details>
  <details><summary>Will it re-upload my entire photo history?</summary>
    <p>No. You choose which albums to sync on the phone; only selected albums are sent, and backfill only covers what you explicitly selected.
    The PC deduplicates by “device + content hash”, so a re-sent file never becomes a second copy.</p>
  </details>
  <details><summary>macOS / Linux / iPhone support?</summary>
    <p>Currently Windows receiver + Android sender only. There is no iOS implementation.</p>
  </details>""",
    "f_repo": "GitHub repository",
    "f_issues": "Feedback / issues",
    "f_home": "Home",
    "f_line": "PhotoBeam v{version} · open source · stays on your LAN",
}


def sha256(path: str) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def human(n: int) -> str:
    return f"{n / (1024 * 1024):.1f} MB"


def render(tpl: dict, root: str, meta: dict) -> str:
    d = dict(tpl)
    for k in list(d.keys()):
        if isinstance(d[k], str):
            d[k] = d[k].format(**meta)
    for k, v in meta.items():
        d.setdefault(k, v)
    d["css"] = CSS
    d["root"] = root
    return PAGE.format(**d)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--version", required=True)
    ap.add_argument("--exe", required=True)
    ap.add_argument("--apk", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--cert", default="fc1596ed855ebbe1f642ab4f54a7b45856b7aa04019aaf46d25305e493ca1821")
    ap.add_argument("--date", default=date.today().isoformat())
    args = ap.parse_args()

    meta = {
        "version": args.version,
        "rel_date": args.date,
        "exe_size": human(os.path.getsize(args.exe)),
        "apk_size": human(os.path.getsize(args.apk)),
        "exe_sha": sha256(args.exe),
        "apk_sha": sha256(args.apk),
        "cert": args.cert,
    }

    os.makedirs(os.path.join(args.out, "en"), exist_ok=True)
    zh = render(ZH, "", meta)
    en = render(EN, "/photobeam/", meta)

    with open(os.path.join(args.out, "index.html"), "w", encoding="utf-8") as f:
        f.write(zh)
    with open(os.path.join(args.out, "en", "index.html"), "w", encoding="utf-8") as f:
        f.write(en)

    print(f"version {meta['version']} page: exe={meta['exe_size']} apk={meta['apk_size']}")
    print(f"exe sha256 {meta['exe_sha']}")
    print(f"apk sha256 {meta['apk_sha']}")
    print(f"written: {args.out}/index.html, {args.out}/en/index.html")
    return 0


if __name__ == "__main__":
    sys.exit(main())
