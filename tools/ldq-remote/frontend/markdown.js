(function (globalScope) {
  "use strict";

  function escapeHtml(text) {
    return String(text || "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function sanitizeReleaseUrl(rawUrl) {
    const trimmed = String(rawUrl || "").trim();
    if (!trimmed) return null;
    if (/^https?:\/\/[^\s<>"]+$/i.test(trimmed)) {
      return trimmed;
    }
    return null;
  }

  function stripHtmlCommentsOutsideFences(input) {
    const lines = input.split("\n");
    const out = [];
    let plainBuf = [];
    let fenceChar = "";
    let fenceLen = 0;

    function flushPlain() {
      if (plainBuf.length > 0) {
        out.push(plainBuf.join("\n").replace(/<!--[\s\S]*?-->/g, ""));
        plainBuf = [];
      }
    }

    for (const line of lines) {
      if (!fenceChar) {
        const m = line.match(/^\s{0,3}(`{3,}|~{3,})(.*)$/);
        if (m) {
          flushPlain();
          fenceChar = m[1][0];
          fenceLen = m[1].length;
          out.push(line);
          continue;
        }
        plainBuf.push(line);
      } else {
        out.push(line);
        const trimmed = line.trim();
        if (
          trimmed.length >= fenceLen &&
          trimmed.split("").every((c) => c === fenceChar)
        ) {
          fenceChar = "";
          fenceLen = 0;
        }
      }
    }
    flushPlain();
    return out.join("\n");
  }

  function isWordChar(ch) {
    return !!ch && /[\p{L}\p{N}_]/u.test(ch);
  }

  function isEscapable(ch) {
    return !!ch && "\\`*_{}[]()#+-.!~><|".includes(ch);
  }

  function findClosingDelimiter(text, startIdx, delim, wordBoundaryCheck) {
    for (let i = startIdx; i <= text.length - delim.length; i++) {
      if (text[i] === "\\") {
        i++;
        continue;
      }
      if (text.startsWith(delim, i)) {
        const after = text[i + delim.length] || "";
        if (!wordBoundaryCheck || !isWordChar(after)) {
          return i;
        }
      }
    }
    return -1;
  }

  function tryParseMarkdownLink(text, startBracket) {
    let i = startBracket + 1;
    let depth = 1;
    while (i < text.length && depth > 0) {
      if (text[i] === "\\") {
        i += 2;
        continue;
      }
      if (text[i] === "[") depth++;
      else if (text[i] === "]") depth--;
      i++;
    }
    if (depth !== 0 || text[i] !== "(") return null;
    const label = text.slice(startBracket + 1, i - 1);
    let j = i + 1;
    let parenDepth = 1;
    while (j < text.length && parenDepth > 0) {
      if (text[j] === "\\") {
        j += 2;
        continue;
      }
      if (text[j] === "(") parenDepth++;
      else if (text[j] === ")") parenDepth--;
      j++;
    }
    if (parenDepth !== 0) return null;
    const rawInner = text.slice(i + 1, j - 1).trim();
    let urlOnly = rawInner;
    if (rawInner.startsWith("<") && rawInner.includes(">")) {
      urlOnly = rawInner.slice(1, rawInner.indexOf(">"));
    } else {
      urlOnly = rawInner.split(/\s+/, 1)[0] || "";
    }
    return { label, url: urlOnly, nextIdx: j };
  }

  function scanBareUrl(text, startIdx) {
    let end = startIdx;
    while (end < text.length && !/[\s<>"']/.test(text[end])) {
      end++;
    }
    while (end > startIdx && ".,;:!?".includes(text[end - 1])) {
      end--;
    }
    if (end > startIdx && text[end - 1] === ")") {
      const sub = text.slice(startIdx, end);
      const opens = (sub.match(/\(/g) || []).length;
      const closes = (sub.match(/\)/g) || []).length;
      if (closes > opens) {
        end--;
      }
    }
    return { url: text.slice(startIdx, end), endIdx: end };
  }

  function renderInlineMarkdownHtml(text) {
    let html = "";
    let buf = "";
    let i = 0;

    function flushBuf() {
      if (buf) {
        html += escapeHtml(buf);
        buf = "";
      }
    }

    while (i < text.length) {
      const ch = text[i];

      if (ch === "\\" && i + 1 < text.length && isEscapable(text[i + 1])) {
        buf += text[i + 1];
        i += 2;
        continue;
      }

      if (ch === "`") {
        let ticks = 0;
        while (text[i + ticks] === "`") ticks++;
        const marker = "`".repeat(ticks);
        const closeIdx = text.indexOf(marker, i + ticks);
        if (closeIdx > i + ticks) {
          flushBuf();
          const codeBody = text.slice(i + ticks, closeIdx).trim();
          html += `<code class="md-code">${escapeHtml(codeBody)}</code>`;
          i = closeIdx + ticks;
          continue;
        }
      }

      if (ch === "[") {
        const parsed = tryParseMarkdownLink(text, i);
        if (parsed) {
          const safeUrl = sanitizeReleaseUrl(parsed.url);
          if (safeUrl) {
            flushBuf();
            html += `<a class="md-link" href="${escapeHtml(safeUrl)}" data-md-href="${escapeHtml(safeUrl)}" target="_blank" rel="noopener noreferrer">${renderInlineMarkdownHtml(parsed.label)}</a>`;
            i = parsed.nextIdx;
            continue;
          }
        }
      }

      if (ch === "<") {
        const closeAngle = text.indexOf(">", i + 1);
        if (closeAngle > i + 1) {
          const inner = text.slice(i + 1, closeAngle);
          if (!inner.includes(" ")) {
            const safeUrl = sanitizeReleaseUrl(inner);
            if (safeUrl) {
              flushBuf();
              html += `<a class="md-link" href="${escapeHtml(safeUrl)}" data-md-href="${escapeHtml(safeUrl)}" target="_blank" rel="noopener noreferrer">${escapeHtml(safeUrl)}</a>`;
              i = closeAngle + 1;
              continue;
            }
          }
        }
      }

      if (/^https?:\/\//i.test(text.slice(i, i + 8))) {
        const prev = i > 0 ? text[i - 1] : "";
        if (!prev || !/[\p{L}\p{N}]/u.test(prev)) {
          const scanned = scanBareUrl(text, i);
          const safeUrl = sanitizeReleaseUrl(scanned.url);
          if (safeUrl) {
            flushBuf();
            html += `<a class="md-link" href="${escapeHtml(safeUrl)}" data-md-href="${escapeHtml(safeUrl)}" target="_blank" rel="noopener noreferrer">${escapeHtml(safeUrl)}</a>`;
            i = scanned.endIdx;
            continue;
          }
        }
      }

      if (ch === "~" && text[i + 1] === "~") {
        const closeIdx = text.indexOf("~~", i + 2);
        if (closeIdx > i + 2) {
          flushBuf();
          html += `<del class="md-del">${renderInlineMarkdownHtml(text.slice(i + 2, closeIdx))}</del>`;
          i = closeIdx + 2;
          continue;
        }
      }

      if ((ch === "*" || ch === "_") && text[i + 1] === ch) {
        const delim = ch + ch;
        const canOpen = ch === "*" || !isWordChar(text[i - 1]);
        if (canOpen) {
          const closeIdx = findClosingDelimiter(text, i + 2, delim, ch === "_");
          if (closeIdx > i + 2) {
            flushBuf();
            html += `<strong class="md-strong">${renderInlineMarkdownHtml(text.slice(i + 2, closeIdx))}</strong>`;
            i = closeIdx + 2;
            continue;
          }
        }
      }

      if (ch === "*" || ch === "_") {
        const delim = ch;
        const nextCh = text[i + 1] || "";
        const canOpen = nextCh && !/\s/.test(nextCh) && (ch === "*" || !isWordChar(text[i - 1]));
        if (canOpen) {
          const closeIdx = findClosingDelimiter(text, i + 1, delim, ch === "_");
          if (closeIdx > i + 1 && !/\s/.test(text[closeIdx - 1])) {
            flushBuf();
            html += `<em class="md-em">${renderInlineMarkdownHtml(text.slice(i + 1, closeIdx))}</em>`;
            i = closeIdx + 1;
            continue;
          }
        }
      }

      buf += ch;
      i++;
    }

    flushBuf();
    return html;
  }

  function isBlockStarter(rawLine, trimmedLine) {
    return (
      /^\s{0,3}(`{3,}|~{3,})/.test(rawLine) ||
      /^#{1,6}\s+/.test(trimmedLine) ||
      /^(\*{3,}|-{3,}|_{3,})\s*$/.test(trimmedLine) ||
      /^\s*>\s?/.test(rawLine) ||
      /^\s*[-*+]\s+/.test(rawLine) ||
      /^\s*\d+[.)]\s+/.test(rawLine)
    );
  }

  function renderReleaseNotesMarkdownHtml(markdown) {
    const raw = String(markdown || "").trim();
    if (!raw) return "";
    const normalized = stripHtmlCommentsOutsideFences(
      raw.replace(/\r\n/g, "\n").replace(/\r/g, "\n")
    );
    const lines = normalized.split("\n");
    const parts = [];
    let i = 0;

    while (i < lines.length) {
      const line = lines[i];
      const trimmed = line.trim();
      if (!trimmed) {
        i++;
        continue;
      }

      const fenceMatch = line.match(/^\s{0,3}(`{3,}|~{3,})(.*)$/);
      if (fenceMatch) {
        const fence = fenceMatch[1];
        const fenceChar = fence[0];
        const codeLines = [];
        i++;
        while (i < lines.length) {
          const cand = lines[i].trim();
          if (cand.length >= fence.length && cand.split("").every((c) => c === fenceChar)) {
            i++;
            break;
          }
          codeLines.push(lines[i]);
          i++;
        }
        parts.push(`<pre class="md-pre"><code>${escapeHtml(codeLines.join("\n"))}</code></pre>`);
        continue;
      }

      const headingMatch = trimmed.match(/^(#{1,6})\s+(.+?)\s*#*$/);
      if (headingMatch) {
        const lvl = Math.min(4, headingMatch[1].length);
        parts.push(`<h${lvl} class="md-h md-h${lvl}">${renderInlineMarkdownHtml(headingMatch[2].trim())}</h${lvl}>`);
        i++;
        continue;
      }

      if (/^(\*{3,}|-{3,}|_{3,})\s*$/.test(trimmed)) {
        parts.push(`<hr class="md-hr" />`);
        i++;
        continue;
      }

      if (/^\s*>\s?/.test(line)) {
        const quoteLines = [];
        while (i < lines.length) {
          const qm = lines[i].match(/^\s*>\s?(.*)$/);
          if (!qm) break;
          quoteLines.push(renderInlineMarkdownHtml(qm[1].trimEnd()));
          i++;
        }
        parts.push(`<blockquote class="md-quote">${quoteLines.join("<br />")}</blockquote>`);
        continue;
      }

      if (/^\s*[-*+]\s+/.test(line)) {
        const items = [];
        while (i < lines.length) {
          const tm = lines[i].match(/^(\s*)[-*+]\s+\[([ xX])]\s+(.*)$/);
          if (tm) {
            const checked = tm[2].toLowerCase() === "x";
            const indent = Math.min(3, Math.floor(tm[1].length / 2));
            const marker = `<span class="md-check ${checked ? "checked" : ""}">${checked ? "☑" : "☐"}</span>`;
            items.push(
              `<li class="md-task" style="margin-left:${-18 + indent * 12}px">${marker}<span>${renderInlineMarkdownHtml(tm[3].trim())}</span></li>`
            );
            i++;
            continue;
          }
          const bm = lines[i].match(/^(\s*)[-*+]\s+(.*)$/);
          if (!bm) break;
          const indent = Math.min(3, Math.floor(bm[1].length / 2));
          items.push(
            `<li style="margin-left:${indent * 12}px">${renderInlineMarkdownHtml(bm[2].trim())}</li>`
          );
          i++;
        }
        parts.push(`<ul class="md-list">${items.join("")}</ul>`);
        continue;
      }

      if (/^\s*\d+[.)]\s+/.test(line)) {
        const items = [];
        while (i < lines.length) {
          const om = lines[i].match(/^(\s*)\d+[.)]\s+(.*)$/);
          if (!om) break;
          const indent = Math.min(3, Math.floor(om[1].length / 2));
          items.push(
            `<li style="margin-left:${indent * 12}px">${renderInlineMarkdownHtml(om[2].trim())}</li>`
          );
          i++;
        }
        parts.push(`<ol class="md-list md-olist">${items.join("")}</ol>`);
        continue;
      }

      const paraLines = [];
      while (i < lines.length) {
        const cur = lines[i];
        const curTrim = cur.trim();
        if (!curTrim || isBlockStarter(cur, curTrim)) break;
        paraLines.push(renderInlineMarkdownHtml(curTrim));
        i++;
      }
      if (paraLines.length > 0) {
        parts.push(`<p class="md-p">${paraLines.join("<br />")}</p>`);
      } else {
        i++;
      }
    }

    return parts.join("");
  }

  globalScope.renderReleaseNotesMarkdownHtml = renderReleaseNotesMarkdownHtml;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = {
      renderReleaseNotesMarkdownHtml,
      renderInlineMarkdownHtml,
      sanitizeReleaseUrl,
    };
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
