import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const {
  renderReleaseNotesMarkdownHtml,
  renderInlineMarkdownHtml,
  sanitizeReleaseUrl,
} = require("./markdown.js");

test("renders GitHub release headings, lists, tasks, quotes, code blocks, and links", () => {
  const md = [
    "<!-- auto-generated comment -->",
    "## LDQ Remote v0.1.5",
    "",
    "### 更新内容",
    "- **多中继修复**：避免 `已被使用` 误报",
    "- [x] 保留 `ldq_remote_streamer` 下划线命名",
    "- [ ] ~~旧行为~~",
    "1. 打开 [Release](https://github.com/LDQONJ/ldq-remote/releases/tag/windows-v0.1.5)",
    "",
    "> 提示：<script>alert(1)</script> 和 [XSS](javascript:alert(1))",
    "",
    "```powershell",
    "tscon 1 /dest:console",
    "```",
  ].join("\n");

  const html = renderReleaseNotesMarkdownHtml(md);
  assert.ok(!html.includes("auto-generated comment"));
  assert.ok(html.includes('<h2 class="md-h md-h2">LDQ Remote v0.1.5</h2>'));
  assert.ok(html.includes('<h3 class="md-h md-h3">更新内容</h3>'));
  assert.ok(html.includes('<strong class="md-strong">多中继修复</strong>'));
  assert.ok(html.includes('<code class="md-code">已被使用</code>'));
  assert.ok(html.includes('class="md-check checked"'));
  assert.ok(html.includes('<code class="md-code">ldq_remote_streamer</code>'));
  assert.ok(html.includes('<del class="md-del">旧行为</del>'));
  assert.ok(html.includes('<ol class="md-list md-olist">'));
  assert.ok(html.includes('data-md-href="https://github.com/LDQONJ/ldq-remote/releases/tag/windows-v0.1.5"'));
  assert.ok(html.includes("&lt;script&gt;alert(1)&lt;/script&gt;"));
  assert.ok(!html.includes("<script>"));
  assert.ok(!html.includes('href="javascript:'));
  assert.ok(!html.includes('data-md-href="javascript:'));
  assert.ok(html.includes("[XSS](javascript:alert(1))"));
  assert.ok(html.includes('<pre class="md-pre"><code>tscon 1 /dest:console</code></pre>'));
});

test("preserves snake_case identifiers without turning underscores into italics", () => {
  const inline = renderInlineMarkdownHtml("版本 windows_v0_1_5 与 _斜体_ 以及 **加粗**");
  assert.equal(
    inline,
    '版本 windows_v0_1_5 与 <em class="md-em">斜体</em> 以及 <strong class="md-strong">加粗</strong>'
  );
  assert.equal(sanitizeReleaseUrl("javascript:alert(1)"), null);
  assert.equal(sanitizeReleaseUrl("https://github.com/LDQONJ/ldq-remote"), "https://github.com/LDQONJ/ldq-remote");
});
