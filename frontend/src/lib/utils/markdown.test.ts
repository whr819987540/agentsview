import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import issueReproductionFixture from "./__fixtures__/unknown-xml-1672.txt?raw";
import { loadAssetImages, renderMarkdown } from "./markdown.js";
import { setAuthToken } from "../api/runtime.js";

/**
 * Parse HTML string into a DOM container for semantic assertions.
 * Avoids brittle exact-string comparisons that break on harmless
 * formatting changes in the renderer or sanitizer.
 */
function parseHTML(html: string): HTMLElement {
  const div = document.createElement("div");
  div.innerHTML = html;
  return div;
}

/**
 * Parse HTML as a full document so special elements like <body>
 * are handled correctly (fragment parsing ignores them).
 */
function parseFullDocument(html: string): Document {
  return new DOMParser().parseFromString(html, "text/html");
}

/**
 * Normalize an href value for security checking. Iteratively
 * decodes HTML entities and percent-encoding (up to 5 passes)
 * until stable, strips control characters, and lowercases — so
 * mixed/nested obfuscation like `%26#106%3Bavascript:` or
 * `&#106;avascript:` is fully resolved and detected.
 */
function tolerantDecodeURI(s: string): string {
  return s.replace(/%[0-9A-Fa-f]{2}/g, (m) => {
    try {
      return decodeURIComponent(m);
    } catch {
      return m;
    }
  });
}

function normalizeHref(raw: string): string {
  const txt = document.createElement("textarea");
  let prev = raw;
  const maxPasses = 5;
  for (let i = 0; i < maxPasses; i++) {
    // HTML entity decode
    txt.innerHTML = prev;
    let cur = txt.value;
    // Strip control characters
    // oxlint-disable-next-line no-control-regex -- intentional: strips control chars used to obfuscate dangerous href schemes
    cur = cur.replace(/[\x00-\x1f\x7f]/g, "");
    // Tolerant percent decode (valid %xx chunks only)
    cur = tolerantDecodeURI(cur);
    if (cur === prev) break;
    prev = cur;
  }
  return prev.toLowerCase();
}

/**
 * Assert that no anchor in the rendered HTML has an href matching
 * the given dangerous scheme pattern. Always runs a raw-HTML scan
 * (including unquoted attribute values) in addition to parsed
 * anchor checks, so dangerous hrefs are caught even when the DOM
 * parser strips or transforms them.
 */
function assertNoAnchorScheme(html: string, scheme: RegExp): void {
  const dom = parseHTML(html);
  const anchors = dom.querySelectorAll("a");
  for (const a of anchors) {
    if (!a.hasAttribute("href")) continue;
    const href = a.getAttribute("href") ?? "";
    const norm = normalizeHref(href);
    expect(norm).not.toMatch(scheme);
  }
  // Always scan raw HTML for href values that the DOM parser
  // may not surface as <a> elements (e.g. stripped tags).
  // Matches quoted and unquoted href attribute values.
  const hrefPattern = /\bhref\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/gi;
  let match: RegExpExecArray | null;
  while ((match = hrefPattern.exec(html)) !== null) {
    const value = match[1] ?? match[2] ?? match[3] ?? "";
    const norm = normalizeHref(value);
    expect(norm).not.toMatch(scheme);
  }
}

describe("renderMarkdown", () => {
  afterEach(() => {
    localStorage.clear();
    vi.unstubAllGlobals();
  });

  describe("block elements", () => {
    it("preserves prose around separated blockquotes", () => {
      const dom = parseHTML(
        renderMarkdown("blabla1\n\n> blabla2\n\nblabla3\n\n> blabla4\n\nblabla5"),
      );
      expect(dom.textContent).toContain("blabla1");
      expect(dom.textContent).toContain("blabla2");
      expect(dom.textContent).toContain("blabla3");
      expect(dom.textContent).toContain("blabla4");
      expect(dom.textContent).toContain("blabla5");
      expect(dom.querySelectorAll("blockquote")).toHaveLength(2);
    });

    it("converts single newlines to <br>", () => {
      const dom = parseHTML(renderMarkdown("line one\nline two"));
      const p = dom.querySelector("p");
      expect(p).not.toBeNull();
      expect(p!.querySelector("br")).not.toBeNull();
      expect(p!.textContent).toBe("line oneline two");
    });
  });

  describe("security and sanitization", () => {
    it("shows script tags as text (XSS)", () => {
      const dom = parseHTML(renderMarkdown('<script>alert("xss")</script>'));
      expect(dom.querySelector("script")).toBeNull();
      expect(dom.textContent!.trim()).toBe('<script>alert("xss")</script>');
    });

    it("strips event handlers (XSS)", () => {
      const dom = parseHTML(renderMarkdown('<img src=x onerror="alert(1)">'));
      const img = dom.querySelector("img");
      expect(img).not.toBeNull();
      expect(img!.hasAttribute("onerror")).toBe(false);
    });

    it("strips javascript: URLs (XSS)", () => {
      const dom = parseHTML(renderMarkdown("[click](javascript:alert(1))"));
      const a = dom.querySelector("a");
      expect(a).not.toBeNull();
      expect(a!.textContent).toBe("click");
      expect(a!.hasAttribute("href")).toBe(false);
    });

    const xssPayloads: Array<{
      name: string;
      input: string;
      assert: (html: string) => void;
    }> = [
      {
        name: "mixed-case javascript: URL",
        input: "[click](jAvAsCrIpT:alert(1))",
        assert(html) {
          const dom = parseHTML(html);
          const a = dom.querySelector("a");
          expect(a).not.toBeNull();
          expect(a!.hasAttribute("href")).toBe(false);
        },
      },
      {
        name: "tab-padded javascript: URL",
        input: "[click](java\tscript:alert(1))",
        assert(html) {
          assertNoAnchorScheme(html, /^javascript:/);
        },
      },
      {
        name: "newline-padded javascript: URL",
        input: "[click](java\nscript:alert(1))",
        assert(html) {
          assertNoAnchorScheme(html, /^javascript:/);
        },
      },
      {
        name: "URL-encoded javascript: scheme",
        input: "[click](&#106;avascript:alert(1))",
        assert(html) {
          assertNoAnchorScheme(html, /^javascript:/);
        },
      },
      {
        name: "data: text/html payload",
        input: "[click](data:text/html,<script>alert(1)</script>)",
        assert(html) {
          assertNoAnchorScheme(html, /^data:/);
        },
      },
      {
        name: "data: base64 payload",
        input: "[click](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)",
        assert(html) {
          assertNoAnchorScheme(html, /^data:/);
        },
      },
      {
        name: "vbscript: URL",
        input: "[click](vbscript:MsgBox(1))",
        assert(html) {
          assertNoAnchorScheme(html, /^vbscript:/);
        },
      },
      {
        name: "onload event handler on body tag",
        input: '<body onload="alert(1)">',
        assert(html) {
          const doc = parseFullDocument(html);
          for (const el of doc.querySelectorAll("*")) {
            expect(el.hasAttribute("onload")).toBe(false);
          }
        },
      },
      {
        name: "onfocus event handler with autofocus",
        input: '<input onfocus="alert(1)" autofocus>',
        assert(html) {
          const dom = parseHTML(html);
          for (const el of dom.querySelectorAll("*")) {
            expect(el.hasAttribute("onfocus")).toBe(false);
          }
        },
      },
      {
        name: "SVG with onload",
        input: '<svg onload="alert(1)">',
        assert(html) {
          const dom = parseHTML(html);
          for (const el of dom.querySelectorAll("*")) {
            expect(el.hasAttribute("onload")).toBe(false);
          }
        },
      },
    ];

    it.each(xssPayloads)("sanitizes $name", ({ input, assert: assertFn }) => {
      assertFn(renderMarkdown(input));
    });

    const pastedStyles = [
      {
        name: "a bare style block",
        input:
          "Fix this page:\n\n<style>\n* { margin: 0; }\n\n.app-row { display: none; }\n</style>\n<h1>Hello</h1>\n\nIt looks wrong.",
      },
      {
        name: "a whole page",
        input:
          "<!DOCTYPE html>\n<html>\n<head>\n<style>\n.app-row { display: none; }\n</style>\n</head>\n<body><h1>Hello</h1></body>\n</html>\n\nIt looks wrong.",
      },
      {
        name: "a style block that never closes",
        input: "<div>\n<style>\n.app-row { display: none; }\n</div>\n\nIt looks wrong.",
      },
      {
        name: "a style tag named in a sentence",
        input: "Why does <style> .app-row { display: none; } not work?\n\nIt looks wrong.",
      },
    ];
    const svgStyle = {
      name: "a style block inside an SVG",
      input:
        '<svg viewBox="0 0 1 1"><style>.app-row { display: none; }</style></svg>\n\nIt looks wrong.',
    };

    describe.each([false, true])("pasted styles, XML blocks preformatted: %s", (preformatted) => {
      const render = (input: string) =>
        renderMarkdown(input, { renderUnknownXmlBlocksAsPreformatted: preformatted });

      it.each([...pastedStyles, svgStyle])("keeps $name from restyling the app", ({ input }) => {
        const appRow = document.createElement("div");
        appRow.className = "app-row";
        const message = parseHTML(render(input));
        document.body.append(appRow, message);
        try {
          expect(getComputedStyle(appRow).display).toBe("block");
          expect(message.querySelector("style")).toBeNull();
        } finally {
          appRow.remove();
          message.remove();
        }
      });

      it.each(pastedStyles)("shows the pasted rules and the text after $name", ({ input }) => {
        const message = parseHTML(render(input));
        for (const style of message.querySelectorAll("style")) style.remove();
        expect(message.textContent).toContain("<style>");
        expect(message.textContent).toContain(".app-row { display: none; }");
        expect(message.textContent).toContain("It looks wrong.");
      });
    });

    // The sanitizer drops these with their text, the HTML parser reads what
    // follows them as raw text, or the browser hides what is inside them.
    const textOnlyTags = [
      "audio",
      "canvas",
      "datalist",
      "dialog",
      "frameset",
      "iframe",
      "math",
      "noembed",
      "noframes",
      "noscript",
      "plaintext",
      "script",
      "select",
      "style",
      "template",
      "textarea",
      "title",
      "video",
      "xmp",
    ];

    describe.each([false, true])("tags that hide text, XML preformatted: %s", (preformatted) => {
      const render = (input: string) =>
        parseHTML(
          renderMarkdown(input, {
            renderUnknownXmlBlocksAsPreformatted: preformatted,
            fileLinksAsText: true,
          }),
        );

      describe.each(textOnlyTags)("%s", (tag) => {
        it.each([
          {
            name: "named in a sentence",
            input: `Why does <${tag}> fail & <b here?`,
            shown: [`Why does <${tag}> fail & <b here?`],
          },
          {
            name: "named at the start of a line",
            input: `<${tag}> fails with \`a < b\` here.`,
            shown: [`<${tag}> fails with a < b here.`],
          },
          {
            name: "closed in a sentence",
            input: `Use <${tag} id="x">a*b*c</${tag}> here.`,
            shown: [`Use <${tag} id="x">a*b*c</${tag}> here.`],
          },
          {
            name: "pasted as a block",
            input: `Look:\n\n<${tag}>\ninner text\n</${tag}>`,
            shown: [`<${tag}>`, "inner text", `</${tag}>`],
          },
          {
            name: "never closed",
            input: `Look:\n\n<${tag}>\ninner text`,
            shown: [`<${tag}>`, "inner text"],
          },
          {
            name: "closed inside other HTML",
            input: `<div>\n<${tag}>a <img src="x.png"> b</${tag}>\n</div>`,
            shown: [`<${tag}>a <img src="x.png"> b</${tag}>`],
          },
          {
            name: "never closed inside other HTML",
            input: `<div>\n<${tag}>\ninner text\n</div>`,
            shown: [`<${tag}>`, "inner text"],
          },
        ])("shows the tag and the message around it when $name", ({ input, shown }) => {
          const message = render(`${input}\n\nThen **more** text.\n\n- a list`);
          for (const text of shown) expect(message.textContent).toContain(text);
          expect(message.textContent).toContain("Then more text.");
          expect(message.querySelector("strong")?.textContent).toBe("more");
          expect(message.querySelector("li")?.textContent).toBe("a list");
          expect(message.querySelector(tag)).toBeNull();
          expect(message.querySelector("img")).toBeNull();
        });
      });

      it.each(["details", "meter", "progress", "rp", "svg"])(
        "shows an unclosed <%s> as text",
        (tag) => {
          for (const input of [`Why does <${tag}> fail?`, `<${tag}>\ninner text`]) {
            const message = render(`${input}\n\nThen **more** text.`);
            expect(message.querySelector(tag)).toBeNull();
            expect(message.textContent).toContain(`<${tag}>`);
            expect(message.querySelector("strong")?.textContent).toBe("more");
          }
        },
      );

      it.each([
        { name: "comment", input: "<!-- a note" },
        { name: "comment inside other HTML", input: "<div>\n<!-- a note\n</div>" },
        { name: "CDATA section", input: "<![CDATA[ a note" },
        { name: "CDATA section inside other HTML", input: "<div>\n<![CDATA[ a note\n</div>" },
        { name: "processing instruction", input: "<?php a note" },
        { name: "declaration", input: "<!DOCTYPE a note" },
        { name: "block tag", input: "<div a note" },
      ])("shows the message after a $name that never closes", ({ input }) => {
        const message = render(`${input}\n\nThen **more** text.`);
        expect(message.textContent).toContain("a note");
        expect(message.textContent).toContain("Then more text.");
        expect(message.querySelector("strong")?.textContent).toBe("more");
      });

      it.each([
        { name: "a CDATA section", input: "Got <![CDATA[ a note ]]> back" },
        { name: "PHP code", input: "Got <?php a note ?> back" },
        { name: "a block of PHP code", input: "<?php\na note\n?>" },
      ])("shows $name as text", ({ input }) => {
        expect(render(input).textContent!.trim()).toBe(input);
      });

      it("shows the message after a leading table column tag", () => {
        expect(render("<col> is a tag.\n\nMore").textContent).toContain("is a tag.");
      });

      it("renders elements that close, and hides closed comments, as before", () => {
        const message = render(
          [
            "<details>",
            "<summary>Logs</summary>",
            "",
            "- **one**",
            "",
            "</details>",
            "",
            '<svg viewBox="0 0 2 2">',
            '<circle cx="1" cy="1" r="1"></circle>',
            "</svg>",
            "",
            'Done <progress value="1" max="2"></progress> <!-- hidden --> now',
            "",
            "<!-- also hidden -->",
          ].join("\n"),
        );
        expect(message.querySelector("details > summary")?.textContent).toBe("Logs");
        expect(message.querySelector("details li > strong")?.textContent).toBe("one");
        expect(message.querySelector("svg > circle")).not.toBeNull();
        expect(message.querySelector("progress")?.getAttribute("max")).toBe("2");
        expect(message.textContent).not.toMatch(/[<>]|hidden/);
      });
    });

    it.each([
      "<script>window.pwned = 1</script>",
      "<script src=https://example.com/a.js></script>",
      "<div><script>window.pwned = 1</script></div>",
      "<div>\n<script>\nx = '<img src=x onerror=alert(1)>'\n</div>",
      "<scr<script>ipt>window.pwned = 1</scr</script>ipt>",
      "<SCRIPT\n>window.pwned = 1</SCRIPT\n>",
      "<textarea><img src=x onerror=alert(1)></textarea>",
      "<textarea></textarea><img src=x onerror=alert(1)>",
      '<noscript><p title="</noscript><img src=x onerror=alert(1)>">',
      '<div><noscript><p title="</noscript><img src=x onerror=alert(1)>"></div>',
      "<title><img src=x onerror=alert(1)></title>",
      "<iframe srcdoc='<script>parent.pwned = 1</script>'></iframe>",
      "<template><img src=x onerror=alert(1)></template>",
      "<svg><title><style><img src=x onerror=alert(1)></style></title></svg>",
      "<svg>\n<script>window.pwned = 1</script>\n</svg>",
      "<svg>\n<foreignObject><iframe src=javascript:alert(1)></iframe></foreignObject>\n</svg>",
      '<div><math><mtext><table><mglyph><style><!--</style><img title="--&gt;&lt;img src=x onerror=alert(1)&gt;">',
      "<!-- <script> --><img src=x onerror=alert(1)><!-- </script> -->",
      "<div>\n<!-- <script> --><img src=x onerror=alert(1)></script>\n</div>",
      "<![CDATA[><img src=x onerror=alert(1)>]]>",
      "<?><img src=x onerror=alert(1)>?>",
      '<link rel="stylesheet" href="https://example.com/a.css"><base href="https://example.com/">',
      '<meta http-equiv="refresh" content="0;url=https://example.com/">',
      '<dialog open style="position:fixed">over the app</dialog>',
      "<details open ontoggle=alert(1)>",
    ])("renders nothing that runs or reaches outside the message: %s", (input) => {
      for (const renderUnknownXmlBlocksAsPreformatted of [false, true]) {
        for (const fileLinksAsText of [false, true]) {
          const message = parseHTML(
            renderMarkdown(input, { renderUnknownXmlBlocksAsPreformatted, fileLinksAsText }),
          );
          expect(
            message.querySelector(
              "script, style, link, base, meta, iframe, object, embed, template, dialog",
            ),
          ).toBeNull();
          for (const element of message.querySelectorAll("*")) {
            for (const { name, value } of element.attributes) {
              expect(name).not.toMatch(/^on|^srcdoc$/i);
              if (name !== "title") expect(value).not.toMatch(/^\s*javascript:/i);
            }
          }
        }
      }
    });

    it("keeps inline styles from lifting message content over the app", () => {
      const dom = parseHTML(
        renderMarkdown(
          '<div style="position: fixed !important; inset: 0; color: red; transform: translate(-50%, -50%)">modal</div>\n\n<p style="POSITION:absolute;top:0">note</p>',
        ),
      );
      const modal = dom.querySelector<HTMLElement>("div")!;
      expect(modal.textContent).toBe("modal");
      expect(modal.style.position).toBe("");
      expect(modal.style.transform).toBe("");
      expect(modal.style.color).toBe("red");
      expect(dom.querySelector<HTMLElement>("p")!.style.position).toBe("");
    });

    it("leaves other inline styles as written", () => {
      const style = "color:red; width: 50%;  background:var(--x)";
      const dom = parseHTML(renderMarkdown(`<span style="${style}">a</span>`));
      expect(dom.querySelector("span")!.getAttribute("style")).toBe(style);
    });
  });

  describe("file links as text", () => {
    const source = "[a](tip.py:12) [b](javascript:1) [c](%3Cimg%3E.py)";
    const targets = (html: string) =>
      [...parseHTML(html).querySelectorAll("a")].map((a) => a.getAttribute("href"));

    it.each([
      ["[tip.py](tip.py)", ["tip.py"]],
      ["[`tip.py`](tip.py)", ["tip.py"]],
      ["[`tip.py`](/home/me/app/tip.py:12)", ["tip.py", "/home/me/app/tip.py:12"]],
      ["[x](/sessions/codex/x)", ["x", "/sessions/codex/x"]],
      ["[x](tip.py:12:5)", ["x", "tip.py:12:5"]],
      ["[x](tip.py:12-20)", ["x", "tip.py:12-20"]],
      ["[guide](file+name.py:12)", ["guide", "file+name.py:12"]],
      ["[x](Makefile:12#L12)", ["x", "Makefile:12#L12"]],
      ["[C:/a/tip.py](C:/a/tip.py)", ["C:/a/tip.py"]],
      [String.raw`[C:\a\tip.py](C:\a\tip.py)`, [String.raw`C:\a\tip.py`]],
      ["[x](file:///home/me/app/tip.py)", ["x", "file:///home/me/app/tip.py"]],
    ])("shows the file link %s as code", (source, shown) => {
      const dom = parseHTML(renderMarkdown(`See ${source}.`, { fileLinksAsText: true }));
      expect(dom.querySelector("a")).toBeNull();
      expect([...dom.querySelectorAll("code")].map((code) => code.textContent)).toEqual(shown);
    });

    it.each(["http://host/sessions/claude/abc?msg=3", "?msg=3", "#notes"])(
      "keeps %s as a link",
      (target) => {
        const dom = parseHTML(renderMarkdown(`See [file](${target}).`, { fileLinksAsText: true }));
        expect(dom.querySelector("a")!.getAttribute("href")).toBe(target);
      },
    );

    it("replaces file links with escaped text only when asked", () => {
      const untouched = [null, null, "%3Cimg%3E.py"];
      expect(targets(renderMarkdown(source))).toEqual(untouched);

      const dom = parseHTML(renderMarkdown(source, { fileLinksAsText: true }));
      expect([...dom.querySelectorAll("code")].map((code) => code.textContent)).toEqual([
        "a",
        "tip.py:12",
        "c",
        "<img>.py",
      ]);
      expect(dom.querySelector("img")).toBeNull();
      expect(targets(dom.innerHTML)).toEqual([null]);
    });

    it("keeps an image in a file link with text", () => {
      const dom = parseHTML(
        renderMarkdown("[![logo](a.png) guide](docs/a.md)", { fileLinksAsText: true }),
      );
      expect(dom.querySelector("a")).toBeNull();
      expect(dom.querySelector("code img")?.getAttribute("alt")).toBe("logo");
      expect(dom.querySelector("code")?.textContent).toBe(" guide");
      expect(dom.textContent?.trim()).toBe("guide docs/a.md");
    });
  });

  describe("custom XML-style prompt tags", () => {
    it("preserves non-HTML prompt tags as literal text", () => {
      const dom = parseHTML(
        renderMarkdown('<policy><rule importance="high">keep tags</rule></policy>'),
      );
      const p = dom.querySelector("p");
      expect(p).not.toBeNull();
      expect(p!.innerHTML).toContain("&lt;policy&gt;");
      expect(p!.innerHTML).toContain('&lt;rule importance="high"&gt;');
      expect(p!.innerHTML).toContain("&lt;/rule&gt;");
      expect(p!.innerHTML).toContain("&lt;/policy&gt;");
      expect(p!.textContent).toContain('<policy><rule importance="high">keep tags</rule></policy>');
    });

    it("keeps standard HTML on the sanitize path", () => {
      const dom = parseHTML(renderMarkdown('<img src=x onerror="alert(1)">'));
      const img = dom.querySelector("img");
      expect(img).not.toBeNull();
      expect(img!.hasAttribute("onerror")).toBe(false);
    });

    it("does not escape custom tags inside inline code spans", () => {
      const dom = parseHTML(renderMarkdown("`<policy>keep tags</policy>`"));
      const code = dom.querySelector("p > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<policy>keep tags</policy>");
    });

    it("does not escape custom tags inside fenced code blocks", () => {
      const dom = parseHTML(renderMarkdown("```\n<policy>keep tags</policy>\n```"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<policy>keep tags</policy>\n");
    });

    it("keeps fence-like lines inside a fenced code block", () => {
      const source = "```\n```not-a-closer\n<policy>\n# heading\n</policy>\n```";
      const omitted = renderMarkdown(source);
      const enabled = renderMarkdown(source, {
        renderUnknownXmlBlocksAsPreformatted: true,
      });

      expect(enabled).toBe(omitted);
      expect(parseHTML(enabled).querySelectorAll("pre > code")).toHaveLength(1);
      expect(parseHTML(enabled).querySelector("pre > code")?.textContent).toContain(
        "<policy>\n# heading\n</policy>",
      );
    });

    it("does not treat backticks in a fence info string as an opening fence", () => {
      const source = "```bad`info\n<policy>\n# heading\n</policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("pre > code")?.textContent).toBe("<policy>\n# heading\n</policy>\n");
    });

    it("keeps a closing tag visible after invalid fence info", () => {
      const source = "<policy>\n```bad`info </policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("pre > code")?.textContent).toBe(`${source}\n`);
    });

    it("uses marked line ending normalization before matching complete blocks", () => {
      const dom = parseHTML(
        renderMarkdown("<policy>\r\n# heading\r\n</policy>", {
          renderUnknownXmlBlocksAsPreformatted: true,
        }),
      );

      expect(dom.querySelector("pre > code")?.textContent).toBe("<policy>\n# heading\n</policy>\n");
    });

    it("keeps markdown angle autolinks intact", () => {
      const dom = parseHTML(renderMarkdown("<https://example.com>"));
      const link = dom.querySelector("p > a");
      expect(link).not.toBeNull();
      expect(link!.textContent).toBe("https://example.com");
      expect(link!.getAttribute("href")).toBe("https://example.com");
    });

    it("keeps native protected constructs inside a complete unknown block", () => {
      for (const [source, expected] of [
        [
          "<policy>\n<https://example.com>\n# heading\n</policy>",
          "<policy>\n<https://example.com>\n# heading\n</policy>\n",
        ],
        [
          "<policy>\n<urn:foo>\n# heading\n</policy>",
          "<policy>\n<urn:foo>\n# heading\n</policy>\n",
        ],
        [
          "<policy>\n<a+b.c-1:foo>\n# heading\n</policy>",
          "<policy>\n<a+b.c-1:foo>\n# heading\n</policy>\n",
        ],
        [
          "<policy>\n[<inner>label</inner>][ref]\n# heading\n</policy>\n\n[ref]: https://example.com",
          "<policy>\n[<inner>label</inner>][ref]\n# heading\n</policy>\n",
        ],
        [
          "<policy>\n<![CDATA[\n<inner>\n</wrong>\n]]>\n# heading\n</policy>",
          "<policy>\n<![CDATA[\n<inner>\n</wrong>\n]]>\n# heading\n</policy>\n",
        ],
        [
          '<policy>\n<!doctype "<inner>\n</wrong>">\n# heading\n</policy>',
          '<policy>\n<!doctype "<inner>\n</wrong>">\n# heading\n</policy>\n',
        ],
        ["<policy>\n\\`\n# heading\n</policy>\n`", "<policy>\n\\`\n# heading\n</policy>\n"],
        [
          "<policy>\n```\n<pre>\n```\n# heading\n</policy>",
          "<policy>\n```\n<pre>\n```\n# heading\n</policy>\n",
        ],
        ["<policy>\n`<pre>`\n# heading\n</policy>", "<policy>\n`<pre>`\n# heading\n</policy>\n"],
        [
          "<policy>\n```\n<!--\n```\n# heading\n</policy>",
          "<policy>\n```\n<!--\n```\n# heading\n</policy>\n",
        ],
        ["<policy>\n`<!--`\n# heading\n</policy>", "<policy>\n`<!--`\n# heading\n</policy>\n"],
        [
          "<policy>\n<!-- <pre> -->\n# heading\n</policy>",
          "<policy>\n<!-- <pre> -->\n# heading\n</policy>\n",
        ],
      ] as const) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );
        expect(dom.querySelector("pre > code")?.textContent).toBe(expected);
      }
    });

    it("keeps namespaced element pairs inside a complete unknown block", () => {
      for (const source of [
        "<policy>\n<ns:item>value</ns:item>\n# heading\n</policy>",
        '<policy>\n<ns:item id="1">\nvalue\n</ns:item>\n# heading\n</policy>',
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );
        expect(dom.querySelector("pre > code")?.textContent).toBe(`${source}\n`);
      }
    });

    it("keeps forward reference definitions available in nested containers", () => {
      for (const source of [
        "<policy>\n[<inner>label</bad>][ref]\n# heading\n</policy>\n\n[ref]: https://example.com",
        "- <policy>\n  [<inner>label</bad>][ref]\n  # heading\n  </policy>\n\n[ref]: https://example.com",
        "> <policy>\n> [<inner>label</bad>][ref]\n> # heading\n> </policy>\n\n[ref]: https://example.com",
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );
        expect(
          [...dom.querySelectorAll("pre > code")].some((code) =>
            code.textContent?.startsWith("<policy>"),
          ),
        ).toBe(true);
      }
    });

    it("preserves namespaced prompt tags as literal text", () => {
      const dom = parseHTML(renderMarkdown("<foo:bar>keep tags</foo:bar>"));
      const p = dom.querySelector("p");
      expect(p).not.toBeNull();
      expect(p!.innerHTML).toContain("&lt;foo:bar&gt;");
      expect(p!.innerHTML).toContain("&lt;/foo:bar&gt;");
      expect(p!.textContent).toContain("<foo:bar>keep tags</foo:bar>");
    });

    it("keeps markdown links with custom-tag labels clickable", () => {
      const dom = parseHTML(renderMarkdown("[<policy>read</policy>](https://example.com)"));
      const link = dom.querySelector("p > a");
      expect(link).not.toBeNull();
      expect(link!.getAttribute("href")).toBe("https://example.com");
      expect(link!.textContent).toBe("<policy>read</policy>");
    });

    it("preserves custom tags inside GFM table cells", () => {
      const dom = parseHTML(renderMarkdown("| A |\n| --- |\n| <policy>keep tags</policy> |"));
      const cell = dom.querySelector("tbody td");
      expect(cell).not.toBeNull();
      expect(cell!.innerHTML).toContain("&lt;policy&gt;");
      expect(cell!.innerHTML).toContain("&lt;/policy&gt;");
      expect(cell!.textContent).toBe("<policy>keep tags</policy>");
    });

    it("renders a complete unknown block as one preformatted code block when enabled", () => {
      const source = "<policy>\n# heading\n\n  indented body\n</policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe(`${source}\n`);
      expect(dom.querySelector("h1")).toBeNull();
      expect(dom.querySelector("ul")).toBeNull();
    });

    it("distinguishes literal XML from fenced code for theming", () => {
      const source = '<policy>\n  Keep &amp; and <item value="a&b"/> literal.\n</policy>';
      const fence = `\`\`\`xml\n${source}\n\`\`\``;
      const dom = parseHTML(
        renderMarkdown(`${source}\n\n${fence}`, {
          renderUnknownXmlBlocksAsPreformatted: true,
        }),
      );

      const xml = dom.querySelector("pre.unknown-xml-block > code");
      expect(xml?.textContent).toBe(`${source}\n`);
      const code = dom.querySelector("pre:not(.unknown-xml-block)");
      expect(code?.querySelector("code.language-xml")?.textContent).toBe(`${source}\n`);
      expect(dom.querySelectorAll("pre.unknown-xml-block")).toHaveLength(1);
    });

    it("renders the issue fixture as one literal code block when enabled", () => {
      const dom = parseHTML(
        renderMarkdown(issueReproductionFixture, {
          renderUnknownXmlBlocksAsPreformatted: true,
        }),
      );
      const codes = dom.querySelectorAll("pre > code");
      expect(codes).toHaveLength(1);
      expect(codes[0]!.textContent).toContain("<current_file_diff>");
      expect(codes[0]!.textContent).toContain("-    # FIXME: replace this");
      expect(codes[0]!.textContent).toContain("+    new_value");
      expect(codes[0]!.textContent).toContain("</current_file_diff>");
      expect(dom.querySelector("h1")).toBeNull();
      expect(dom.querySelector("ul")).toBeNull();
    });

    it("renders each complete unknown block when several follow one another", () => {
      const dom = parseHTML(
        renderMarkdown(
          "<first-policy>\n# first\n</first-policy>\n\n<second-policy>\n# second\n</second-policy>",
          { renderUnknownXmlBlocksAsPreformatted: true },
        ),
      );
      const codes = dom.querySelectorAll("pre > code");

      expect(codes).toHaveLength(2);
      expect(codes[0]!.textContent).toContain("<first-policy>");
      expect(codes[1]!.textContent).toContain("<second-policy>");
      expect(dom.querySelectorAll("h1")).toHaveLength(0);
    });

    it("keeps the current Markdown behavior when the mode is omitted or false", () => {
      const omitted = parseHTML(renderMarkdown(issueReproductionFixture));
      const explicitFalse = parseHTML(
        renderMarkdown(issueReproductionFixture, {
          renderUnknownXmlBlocksAsPreformatted: false,
        }),
      );

      expect(omitted.querySelector("h1")).not.toBeNull();
      expect(omitted.querySelector("ul")).not.toBeNull();
      expect(explicitFalse.innerHTML).toBe(omitted.innerHTML);
    });

    it("leaves incomplete and mismatched blocks on the escaped Markdown path", () => {
      for (const source of [
        "<policy>\n# heading",
        "<policy>body</other>",
        "<policy>\n<rule>\n# heading\n</policy>\n</rule>",
        "Intro\n<policy>\n<rule>\n# heading\n</policy>\n</rule>",
        "Intro\n<policy>\n<rule>\n# heading\n</rule>\n</wrong>\n</policy>\nAfter",
        "<policy />",
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );
        expect(dom.querySelector("pre > code")).toBeNull();
        expect(dom.textContent).toContain(source.split("\n")[0]!);
      }
    });

    it("leaves an unmatched block after prose on the current path", () => {
      const source = "Hello **world**\n<policy>\n# heading\nmore prose";
      const omitted = renderMarkdown(source);
      const enabled = renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true });

      expect(enabled).toBe(omitted);
      expect(parseHTML(enabled).querySelector("h1")).not.toBeNull();
    });

    it("preserves prose before a complete block", () => {
      const source = "Intro **text**\n<policy>\n# heading\n</policy>\nAfter";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("p")?.textContent).toContain("Intro text");
      expect(dom.querySelector("pre > code")?.textContent).toBe("<policy>\n# heading\n</policy>\n");
      expect(dom.textContent).toContain("After");
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("captures a complete block across a blank line", () => {
      const source = "Intro\n<outer>\n# heading\n\nmore\n</outer>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelectorAll("pre > code")).toHaveLength(1);
      expect(dom.querySelector("pre > code")?.textContent).toContain("# heading\n\nmore");
      expect(dom.querySelector("h1")).toBeNull();
    });

    it.each([
      { label: "emphasis", source: "*before\n<policy>\n# heading\n</policy>\nafter*" },
      { label: "strong", source: "**before\n<policy>\n# heading\n</policy>\nafter**" },
      { label: "strikethrough", source: "~~before\n<policy>\n# heading\n</policy>\nafter~~" },
    ])("does not split multiline $label around an XML-looking line", ({ source }) => {
      const omitted = renderMarkdown(source);
      const enabled = renderMarkdown(source, {
        renderUnknownXmlBlocksAsPreformatted: true,
      });

      expect(enabled).toBe(omitted);
      expect(parseHTML(enabled).querySelector("pre > code")).toBeNull();
    });

    it("preserves indentation when a complete block follows prose", () => {
      const source = "Intro\n  <policy>\n# heading\n  </policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("p")?.textContent).toContain("Intro");
      expect(dom.querySelector("pre > code")?.textContent).toBe(
        "  <policy>\n# heading\n  </policy>\n",
      );
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("preserves Markdown prefixes before later complete blocks", () => {
      for (const source of [
        "<one>\n# one\n</one>\nIntro **text**\n<two>\n# two\n</two>",
        "<one>\n# one\n</one>\n- Intro **text**\n  <two>\n  # two\n  </two>",
        "<one>\n# one\n</one>\nIntro **outside**\n\n- Intro **inside**\n  <two>\n  # two\n  </two>",
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );

        if (source.includes("Intro **text**")) {
          expect(dom.querySelector("strong")?.textContent).toBe("text");
        } else {
          expect(dom.querySelector("strong")).not.toBeNull();
        }
        expect(dom.querySelectorAll("pre > code")).toHaveLength(2);
        expect(dom.querySelector("h1")).toBeNull();
        if (source.includes("- Intro")) {
          expect(dom.querySelector("li pre > code")).not.toBeNull();
        }
      }
    });

    it("captures complete blocks inside list and blockquote items", () => {
      for (const source of [
        "- <policy>\n  # heading\n  </policy>",
        "> <policy>\n> # heading\n> </policy>",
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );

        expect(dom.querySelector("pre > code")?.textContent).toContain("<policy>");
        expect(
          source.startsWith("-")
            ? dom.querySelector("li pre > code")
            : dom.querySelector("blockquote pre > code"),
        ).not.toBeNull();
        expect(dom.querySelector("h1")).toBeNull();
      }
    });

    it("captures a later line-start block after inline XML in transformed items", () => {
      for (const source of [
        "- Intro <one>\n  # one\n  </one>\n- <two>\n  # two\n  </two>",
        "> Intro <one>\n> # one\n> </one>\n> <two>\n> # two\n> </two>",
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );

        expect(dom.querySelectorAll("pre > code"), source).toHaveLength(1);
        expect(dom.querySelector("pre > code")?.textContent, source).toContain("<two>");
        expect(dom.querySelector("h1")?.textContent, source).toBe("one");
      }
    });

    it("keeps known HTML closing tags on the HTML path", () => {
      const dom = parseHTML(
        renderMarkdown("  </div>\n</span>\n<policy>\n# heading\n</policy>", {
          renderUnknownXmlBlocksAsPreformatted: true,
        }),
      );

      expect(dom.querySelector("pre > code")?.textContent).toBe("<policy>\n# heading\n</policy>\n");
      expect(dom.textContent).not.toContain("</div>");
    });

    it("captures one block in the second list item", () => {
      const source =
        "- Intro <policy>\n  # heading\n  </policy>\n- <policy>\n  # heading\n  </policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelectorAll("pre > code")).toHaveLength(1);
      expect(dom.querySelector("li pre > code")?.textContent).toContain("<policy>");
    });

    it("keeps blocks inside ordered, nested, and sibling list items", () => {
      const source = [
        "1. <ordered>\n   # one\n   </ordered>",
        "- outer\n  - <nested>\n    # two\n    </nested>",
        "- <first>\n  # one\n  </first>\n- <second>\n  # two\n  </second>",
      ].join("\n");
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("ol li pre > code")?.textContent).toContain("<ordered>");
      expect(dom.querySelector("ul ul li pre > code")?.textContent).toContain("<nested>");
      expect(dom.querySelectorAll("ul > li > pre > code")).toHaveLength(3);
    });

    it("captures an independent block after malformed nesting and a blank line", () => {
      const source = "<outer>\n<inner>\n</outer>\n\n<later>\n# later\n</later>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelectorAll("pre > code")).toHaveLength(1);
      expect(dom.querySelector("pre > code")?.textContent).toContain("<later>");
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("recovers after an incomplete candidate and a blank line", () => {
      const source = "<outer>\n<inner>\n\n<later>\n# later\n</later>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelectorAll("pre > code")).toHaveLength(1);
      expect(dom.querySelector("pre > code")?.textContent).toContain("<later>");
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("does not recover a malformed block without a blank-line boundary", () => {
      const source = "Intro\n<policy>\n<rule>\n# heading\n</rule>\n</wrong>\n</policy>\nAfter";
      const omitted = renderMarkdown(source);
      const enabled = renderMarkdown(source, {
        renderUnknownXmlBlocksAsPreformatted: true,
      });

      expect(enabled).toBe(omitted);
      expect(parseHTML(enabled).querySelector("pre > code")).toBeNull();
    });

    it("does not treat unresolved or protected reference definitions as links", () => {
      for (const source of [
        "<policy>\n[<inner>label</bad>][constructor]\n# heading\n</policy>",
        "<policy>\n[<inner>label</bad>][ref]\n# heading\n</policy>\n\n```\n[ref]: https://example.com\n```",
        "<policy>\n[<inner>label</bad>][ref]\n# heading\n</policy>\n\n<!--\n[ref]: https://example.com\n-->",
      ]) {
        const omitted = renderMarkdown(source);
        const enabled = renderMarkdown(source, {
          renderUnknownXmlBlocksAsPreformatted: true,
        });

        expect(enabled).toBe(omitted);
        expect(
          [...parseHTML(enabled).querySelectorAll("pre > code")].some((code) =>
            code.textContent?.startsWith("<policy>"),
          ),
        ).toBe(false);
      }
    });

    it("bounds the candidate search for Markdown without unknown tags", () => {
      const source = "Intro **text**\n\n- one\n- two\n\n> quoted\n\n```\ncode\n```";

      expect(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true })).toBe(
        renderMarkdown(source),
      );
    });

    it("captures complete blocks with up to three leading spaces", () => {
      const source = "  <policy>\n# heading\n  </policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("pre > code")?.textContent).toBe(`${source}\n`);
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("balances nested blocks with the same tag name", () => {
      const source = "<example>\n1\n<example>\ninner\n</example>\ntail\n</example>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));
      const code = dom.querySelector("pre > code");

      expect(code).not.toBeNull();
      expect(code!.textContent).toBe(`${source}\n`);
      expect(dom.querySelector("p")).toBeNull();
    });

    it("keeps protected tags inside a captured block literal", () => {
      const tick = String.fromCharCode(96);
      for (const source of [
        `<policy>\n${tick.repeat(3)}\n<inner>\n# heading\n</inner>\n${tick.repeat(3)}\n</policy>`,
        `<policy>\n${tick}<inner>\n# heading\n</inner>${tick}\n</policy>`,
      ]) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );

        expect(dom.querySelector("pre > code")?.textContent).toBe(`${source}\n`);
        expect(dom.querySelector("h1")).toBeNull();
      }
    });

    it("finds a block after a valid inline code span with a different inner run", () => {
      const tick = String.fromCharCode(96);
      const source =
        "prefix " +
        tick +
        "literal " +
        tick.repeat(2) +
        " inside" +
        tick +
        "\n<later>\n# later\n</later>\n" +
        tick.repeat(2) +
        " after";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("p > code")?.textContent).toBe("literal `` inside");
      expect(dom.querySelector("pre > code")?.textContent).toContain("<later>");
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("ignores backticks in HTML attributes and invalid fence info", () => {
      const sources = [
        '<img title="`">\n<later>\n# later\n</later>\n` after',
        "Intro\n```bad`info\n<later>\n# later\n</later>\n`` after",
      ];

      for (const source of sources) {
        const dom = parseHTML(
          renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }),
        );
        expect(dom.querySelector("pre > code")?.textContent).toContain("<later>");
        expect(dom.querySelector("h1")).toBeNull();
      }
    });

    it("keeps a multiline inline span opened at source start intact", () => {
      const tick = String.fromCharCode(96);
      for (const source of [
        "`before\n<later>\nbody\n</later>\nafter`",
        "`before `` inner\n<later>\nbody\n</later>\nafter`",
        "Intro\n" + "\\" + tick.repeat(2) + "before\n<later>\nbody\n</later>\nafter" + tick,
        "Intro " + "\\\\" + tick + "before\n<later>\nbody\n</later>\nafter" + tick,
      ]) {
        const omitted = renderMarkdown(source);
        const enabled = renderMarkdown(source, {
          renderUnknownXmlBlocksAsPreformatted: true,
        });

        expect(enabled).toBe(omitted);
        expect(parseHTML(enabled).querySelector("p > code")?.textContent).toContain(
          "<later> body </later>",
        );
        expect(parseHTML(enabled).querySelector("pre > code")).toBeNull();
      }
    });

    it("captures a block before a later unmatched inline delimiter", () => {
      const source = "Intro\n<later>\n# later\n</later>\nafter `code`";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("pre > code")?.textContent).toContain("<later>");
      expect(dom.querySelector("h1")).toBeNull();
    });

    it("keeps internal whitespace inside the captured block", () => {
      const source = "<policy>\n\n    first\n\n      second\n\n</policy>";
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));
      expect(dom.querySelector("pre > code")!.textContent).toBe(`${source}\n`);
    });

    it("uses separate cache entries for the two rendering modes", () => {
      const source = "<cache-policy>\n# cached heading\n</cache-policy>";
      const defaultHtml = renderMarkdown(source, {
        renderUnknownXmlBlocksAsPreformatted: false,
      });
      const preformattedHtml = renderMarkdown(source, {
        renderUnknownXmlBlocksAsPreformatted: true,
      });

      expect(renderMarkdown(source)).toBe(defaultHtml);
      expect(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true })).toBe(
        preformattedHtml,
      );
      expect(preformattedHtml).not.toBe(defaultHtml);

      const reverseSource = "<reverse-cache-policy>\n# reverse heading\n</reverse-cache-policy>";
      const reversePreformatted = renderMarkdown(reverseSource, {
        renderUnknownXmlBlocksAsPreformatted: true,
      });
      const reverseDefault = renderMarkdown(reverseSource, {
        renderUnknownXmlBlocksAsPreformatted: false,
      });

      expect(renderMarkdown(reverseSource, { renderUnknownXmlBlocksAsPreformatted: true })).toBe(
        reversePreformatted,
      );
      expect(renderMarkdown(reverseSource)).toBe(reverseDefault);
      expect(reversePreformatted).not.toBe(reverseDefault);
    });

    it("preserves protected Markdown paths when enabled", () => {
      const dom = parseHTML(
        renderMarkdown(
          '<img src=x onerror="alert(1)">\n\n<bash-input>echo hi</bash-input>\n\n`<policy>inline</policy>`\n\n```\n<policy>fenced</policy>\n```',
          { renderUnknownXmlBlocksAsPreformatted: true },
        ),
      );
      expect(dom.querySelector("img")!.hasAttribute("onerror")).toBe(false);
      expect(dom.querySelector("p > code")!.textContent).toBe("<policy>inline</policy>");
      expect(dom.querySelectorAll("pre > code")[0]!.textContent).toBe("!echo hi\n");
      expect(dom.querySelectorAll("pre > code")[1]!.textContent).toBe("<policy>fenced</policy>\n");
    });

    it("does not capture unknown tags inside multiline inline code or known HTML", () => {
      for (const source of [
        "prefix `\n<policy>\n# heading\n</policy>\n` suffix",
        "Intro <span>\n<policy>\n# heading\n</policy>\n</span>",
      ]) {
        const omitted = renderMarkdown(source);
        const enabled = renderMarkdown(source, {
          renderUnknownXmlBlocksAsPreformatted: true,
        });

        expect(enabled).toBe(omitted);
        expect(parseHTML(enabled).querySelector("pre > code")).toBeNull();
      }
    });

    it("does not capture unknown tags inside HTML comments", () => {
      for (const source of [
        "Intro <!--\n<policy>\n# heading\n</policy>\n-->",
        'Intro <script>const x = "<!--";</script>\n<policy>\n# later\n</policy>',
      ]) {
        const omitted = renderMarkdown(source);
        const enabled = renderMarkdown(source, {
          renderUnknownXmlBlocksAsPreformatted: true,
        });

        if (source.startsWith("Intro <!--")) {
          expect(enabled).toBe(omitted);
          expect(parseHTML(enabled).querySelector("pre > code")).toBeNull();
        } else {
          expect(parseHTML(enabled).querySelector("pre > code")?.textContent).toContain("<policy>");
        }
      }
    });

    it("treats comment-like text in an XML attribute as literal", () => {
      const source = '<policy data="<!--">\n# body\n</policy>';
      const dom = parseHTML(renderMarkdown(source, { renderUnknownXmlBlocksAsPreformatted: true }));

      expect(dom.querySelector("pre > code")?.textContent).toBe(`${source}\n`);
    });
  });

  describe("Claude Code shell shortcuts", () => {
    it("renders <bash-input> as a shell code block with ! prefix", () => {
      const dom = parseHTML(renderMarkdown("<bash-input>git pull origin main</bash-input>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("!git pull origin main\n");
      // Tag itself must not survive in the output.
      expect(dom.innerHTML).not.toMatch(/<\/?bash-input>/);
    });

    it("preserves multi-line commands in <bash-input>", () => {
      const dom = parseHTML(renderMarkdown("<bash-input>cd /tmp\nls -la</bash-input>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("!cd /tmp\nls -la\n");
    });

    it("renders <bash-stdout> as an unlabelled code block", () => {
      const dom = parseHTML(renderMarkdown("<bash-stdout>hello world</bash-stdout>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("hello world\n");
      expect(dom.innerHTML).not.toMatch(/<\/?bash-stdout>/);
    });

    it("renders <bash-stderr> as an unlabelled code block", () => {
      const dom = parseHTML(renderMarkdown("<bash-stderr>oops</bash-stderr>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("oops\n");
      expect(dom.innerHTML).not.toMatch(/<\/?bash-stderr>/);
    });

    it("drops empty <bash-stdout> and <bash-stderr> blocks", () => {
      const dom = parseHTML(
        renderMarkdown(
          "<bash-input>true</bash-input>" +
            "<bash-stdout></bash-stdout>" +
            "<bash-stderr></bash-stderr>",
        ),
      );
      const codes = dom.querySelectorAll("pre > code");
      expect(codes.length).toBe(1);
      expect(codes[0]!.textContent).toBe("!true\n");
    });

    it("handles input with backticks by picking a longer fence", () => {
      const dom = parseHTML(
        renderMarkdown("<bash-input>echo ```triple``` and ` single`</bash-input>"),
      );
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("!echo ```triple``` and ` single`\n");
    });

    it("handles consecutive input/stdout pair", () => {
      const dom = parseHTML(
        renderMarkdown("<bash-input>echo hi</bash-input>" + "<bash-stdout>hi\n</bash-stdout>"),
      );
      const codes = dom.querySelectorAll("pre > code");
      expect(codes.length).toBe(2);
      expect(codes[0]!.textContent).toBe("!echo hi\n");
      expect(codes[1]!.textContent).toBe("hi\n");
    });

    it("leaves wrappers inside fenced code blocks alone", () => {
      // The user is talking ABOUT the tag, not invoking one. The
      // marked extension runs at the lexer level, so once the
      // fenced block consumes these characters they are never
      // re-tokenized as wrappers.
      const dom = parseHTML(renderMarkdown("```\n<bash-input>echo hi</bash-input>\n```"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<bash-input>echo hi</bash-input>\n");
    });

    it("leaves wrappers inside indented code blocks alone", () => {
      const dom = parseHTML(renderMarkdown("    <bash-input>echo hi</bash-input>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<bash-input>echo hi</bash-input>\n");
    });

    it("leaves custom tags inside longer-closing fences alone", () => {
      const dom = parseHTML(renderMarkdown("~~~\n<policy>keep tags</policy>\n~~~~"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<policy>keep tags</policy>\n");
    });

    it("leaves custom tags inside unclosed fences alone", () => {
      const dom = parseHTML(renderMarkdown("~~~\n<policy>keep tags</policy>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<policy>keep tags</policy>\n");
    });

    it("tags the input block with language-shell", () => {
      const html = renderMarkdown("<bash-input>echo hi</bash-input>");
      expect(html).toMatch(/<code[^>]*class="language-shell"/);
    });

    it("preserves leading whitespace and indentation in stdout", () => {
      // Shell output frequently has indentation that's meaningful
      // (tree output, table layouts, log-line columns). Trimming
      // would corrupt the transcript.
      const dom = parseHTML(
        renderMarkdown("<bash-stdout>  line one\n    nested\n  line two</bash-stdout>"),
      );
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("  line one\n    nested\n  line two\n");
    });

    it("preserves leading and trailing blank lines in stdout", () => {
      const dom = parseHTML(renderMarkdown("<bash-stdout>\n\nbody\n\n</bash-stdout>"));
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      // marked normalizes the final newline but leading blanks
      // and the interior blank-line structure are preserved.
      expect(code!.textContent).toMatch(/^\n\nbody\n/);
    });

    it("leaves custom tags inside bash output literal", () => {
      const dom = parseHTML(
        renderMarkdown("<bash-stdout><policy>keep tags</policy></bash-stdout>"),
      );
      const code = dom.querySelector("pre > code");
      expect(code).not.toBeNull();
      expect(code!.textContent).toBe("<policy>keep tags</policy>\n");
    });
  });

  describe("strikethrough", () => {
    it("keeps single tildes literal by default for ranges and estimates", () => {
      const estimates = parseHTML(
        renderMarkdown("~520~620 PR / ~1,400~1,750 commits (~4,360~5,360)"),
      );
      expect(estimates.querySelectorAll("del")).toHaveLength(0);
      expect(estimates.querySelector("p")?.textContent).toBe(
        "~520~620 PR / ~1,400~1,750 commits (~4,360~5,360)",
      );

      const ranges = parseHTML(renderMarkdown("Target 100~600 lines, commit 50~250 lines"));
      expect(ranges.querySelectorAll("del")).toHaveLength(0);
      expect(ranges.querySelector("p")?.textContent).toBe(
        "Target 100~600 lines, commit 50~250 lines",
      );

      const boldRange = parseHTML(renderMarkdown("Average ~2,170 lines split into **6~7 PRs**"));
      expect(boldRange.querySelectorAll("del")).toHaveLength(0);
      expect(boldRange.querySelector("strong")?.textContent).toBe("6~7 PRs");
    });

    it("renders double-tilde strikethrough while preserving single tildes by default", () => {
      const dom = parseHTML(renderMarkdown("~approx~ and ~~removed~~ and ~~520~620~~"));
      expect([...dom.querySelectorAll("del")].map((el) => el.textContent)).toEqual([
        "removed",
        "520~620",
      ]);
      expect(dom.querySelector("p")?.textContent).toBe("~approx~ and removed and 520~620");
    });

    it("renders single-tilde strikethrough when opted in and caches modes separately", () => {
      const source = "~520~620 PR";
      const defaultDom = parseHTML(renderMarkdown(source));
      const optedInDom = parseHTML(renderMarkdown(source, { singleTildeStrikethrough: true }));

      expect(defaultDom.querySelectorAll("del")).toHaveLength(0);
      expect(defaultDom.querySelector("p")?.textContent).toBe("~520~620 PR");
      expect([...optedInDom.querySelectorAll("del")].map((el) => el.textContent)).toEqual(["520"]);
      expect(optedInDom.querySelector("p")?.textContent).toBe("520620 PR");
      expect(renderMarkdown(source)).toBe(defaultDom.innerHTML);
    });

    it("aligns preformatted XML block scanning with single-tilde strikethrough", () => {
      const wrappedHeading = "~before\n<policy>\n# heading\n</policy>\nafter~";
      const defaultHeadingDom = parseHTML(
        renderMarkdown(wrappedHeading, { renderUnknownXmlBlocksAsPreformatted: true }),
      );
      expect(defaultHeadingDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
        "<policy>\n# heading\n</policy>\n",
      );
      expect(defaultHeadingDom.querySelector("h1")).toBeNull();

      const optedInHeadingDefault = renderMarkdown(wrappedHeading, {
        singleTildeStrikethrough: true,
      });
      const optedInHeadingPreformatted = renderMarkdown(wrappedHeading, {
        renderUnknownXmlBlocksAsPreformatted: true,
        singleTildeStrikethrough: true,
      });
      expect(optedInHeadingPreformatted).toBe(optedInHeadingDefault);
      expect(parseHTML(optedInHeadingPreformatted).querySelector("pre > code")).toBeNull();

      const wrappedParagraph = "~before\n<policy>\nbody\n</policy>\nafter~";
      const defaultParagraphDom = parseHTML(
        renderMarkdown(wrappedParagraph, { renderUnknownXmlBlocksAsPreformatted: true }),
      );
      expect(defaultParagraphDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
        "<policy>\nbody\n</policy>\n",
      );
      expect(defaultParagraphDom.querySelector("del")).toBeNull();

      const optedInParagraphDom = parseHTML(
        renderMarkdown(wrappedParagraph, {
          renderUnknownXmlBlocksAsPreformatted: true,
          singleTildeStrikethrough: true,
        }),
      );
      expect(optedInParagraphDom.querySelector("pre > code")).toBeNull();
      expect(optedInParagraphDom.querySelector("del")).not.toBeNull();

      const acrossTag = "<policy>\n~100\n</policy>\n~200";
      const acrossTagDom = parseHTML(
        renderMarkdown(acrossTag, { renderUnknownXmlBlocksAsPreformatted: true }),
      );
      expect(acrossTagDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
        "<policy>\n~100\n</policy>\n",
      );
    });

    it("skips rejected multi-tilde runs atomically when scanning preformatted XML blocks", () => {
      for (const singleTildeStrikethrough of [false, true]) {
        const insideTriple = "<policy>\nTarget: ~~~100\n# heading\n</policy>\n200~~";
        const insideTripleDom = parseHTML(
          renderMarkdown(insideTriple, {
            renderUnknownXmlBlocksAsPreformatted: true,
            singleTildeStrikethrough,
          }),
        );
        expect(insideTripleDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
          "<policy>\nTarget: ~~~100\n# heading\n</policy>\n",
        );
        expect(insideTripleDom.querySelector("h1")).toBeNull();
        expect(insideTripleDom.querySelector("del")).toBeNull();

        for (const beforeBlock of [
          "Target: ~~~100\n<policy>\nbody\n</policy>\n200~~",
          "Target: ~~~~100\n<policy>\nbody\n</policy>\n200~~",
        ]) {
          const dom = parseHTML(
            renderMarkdown(beforeBlock, {
              renderUnknownXmlBlocksAsPreformatted: true,
              singleTildeStrikethrough,
            }),
          );
          expect(dom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
            "<policy>\nbody\n</policy>\n",
          );
          expect(dom.querySelector("del")).toBeNull();
        }

        const insideDouble = "<policy>\nTarget: ~~100\n# heading\n</policy>\nRange: 200~300";
        const insideDoubleDom = parseHTML(
          renderMarkdown(insideDouble, {
            renderUnknownXmlBlocksAsPreformatted: true,
            singleTildeStrikethrough,
          }),
        );
        expect(insideDoubleDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
          "<policy>\nTarget: ~~100\n# heading\n</policy>\n",
        );
        expect(insideDoubleDom.querySelector("h1")).toBeNull();
        expect(insideDoubleDom.querySelector("del")).toBeNull();

        const beforeDouble = "Target: ~~100\n<policy>\nbody\n</policy>\nRange: 200~300";
        const beforeDoubleDom = parseHTML(
          renderMarkdown(beforeDouble, {
            renderUnknownXmlBlocksAsPreformatted: true,
            singleTildeStrikethrough,
          }),
        );
        expect(beforeDoubleDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
          "<policy>\nbody\n</policy>\n",
        );
        expect(beforeDoubleDom.querySelector("del")).toBeNull();

        // An escaped leading tilde leaves a real double-tilde strikethrough.
        const escapedTriple = "Target: \\~~~100\n<policy>\nbody\n</policy>\n200~~";
        const escapedTripleBase = renderMarkdown(escapedTriple, {
          singleTildeStrikethrough,
        });
        const escapedTriplePre = renderMarkdown(escapedTriple, {
          renderUnknownXmlBlocksAsPreformatted: true,
          singleTildeStrikethrough,
        });
        expect(escapedTriplePre).toBe(escapedTripleBase);
        expect(parseHTML(escapedTriplePre).querySelector("pre.unknown-xml-block")).toBeNull();
        expect(parseHTML(escapedTriplePre).querySelector("del")).not.toBeNull();

        // A rejected triple-tilde before a valid double-tilde strikethrough still matches Marked.
        const rejectedThenValid = "a~~~b~~c\n<policy>\nbody\n</policy>\nd~~";
        const rejectedThenValidBase = renderMarkdown(rejectedThenValid, {
          singleTildeStrikethrough,
        });
        const rejectedThenValidPre = renderMarkdown(rejectedThenValid, {
          renderUnknownXmlBlocksAsPreformatted: true,
          singleTildeStrikethrough,
        });
        expect(rejectedThenValidPre).toBe(rejectedThenValidBase);
        expect(parseHTML(rejectedThenValidPre).querySelector("pre.unknown-xml-block")).toBeNull();
        expect(parseHTML(rejectedThenValidPre).querySelector("del")).not.toBeNull();
      }

      // Escaping one tilde of ~~ leaves a single tilde, which strikes only when opted in.
      const escapedDouble = "Target: \\~~100\n<policy>\nbody\n</policy>\n200~300";
      const defaultEscapedDouble = parseHTML(
        renderMarkdown(escapedDouble, {
          renderUnknownXmlBlocksAsPreformatted: true,
          singleTildeStrikethrough: false,
        }),
      );
      expect(defaultEscapedDouble.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
        "<policy>\nbody\n</policy>\n",
      );
      expect(defaultEscapedDouble.querySelector("del")).toBeNull();

      const optedInEscapedDoubleBase = renderMarkdown(escapedDouble, {
        singleTildeStrikethrough: true,
      });
      const optedInEscapedDoublePre = renderMarkdown(escapedDouble, {
        renderUnknownXmlBlocksAsPreformatted: true,
        singleTildeStrikethrough: true,
      });
      expect(optedInEscapedDoublePre).toBe(optedInEscapedDoubleBase);
      expect(parseHTML(optedInEscapedDoublePre).querySelector("pre.unknown-xml-block")).toBeNull();
      expect(parseHTML(optedInEscapedDoublePre).querySelector("del")).not.toBeNull();
    });

    it("does not bridge strikethrough across blank lines when scanning preformatted XML blocks", () => {
      for (const singleTildeStrikethrough of [false, true]) {
        for (const source of [
          "<policy>\nTarget: ~~100\n# heading\n</policy>\n\nLater 200~~",
          "<policy>\nTarget: ~~100\n\n# heading\n</policy>\n\nLater 200~~",
          "<policy>\r\nTarget: ~~100\r\n# heading\r\n</policy>\r\n  \r\nLater 200~~",
        ]) {
          const dom = parseHTML(
            renderMarkdown(source, {
              renderUnknownXmlBlocksAsPreformatted: true,
              singleTildeStrikethrough,
            }),
          );
          const expectedBlock = source.split(/\r?\n[ \t]*\r?\nLater/)[0]!.replace(/\r\n/g, "\n");
          expect(dom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
            `${expectedBlock}\n`,
          );
          expect(dom.querySelector("h1")).toBeNull();
          expect(dom.querySelector("del")).toBeNull();
        }
      }

      const singleAcrossBlank = "<policy>\nTarget: ~100\n# heading\n</policy>\n\nLater ~200";
      const singleDom = parseHTML(
        renderMarkdown(singleAcrossBlank, {
          renderUnknownXmlBlocksAsPreformatted: true,
          singleTildeStrikethrough: true,
        }),
      );
      expect(singleDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
        "<policy>\nTarget: ~100\n# heading\n</policy>\n",
      );
      expect(singleDom.querySelector("h1")).toBeNull();
      expect(singleDom.querySelector("del")).toBeNull();

      // A genuine same-paragraph strikethrough wrapping a literal closing tag inside the XML
      // block still remains protected so the outer closing tag ends the block.
      const protectedCloser = "<policy>\n~~</policy>~~\n# heading\n</policy>";
      const protectedDom = parseHTML(
        renderMarkdown(protectedCloser, {
          renderUnknownXmlBlocksAsPreformatted: true,
        }),
      );
      expect(protectedDom.querySelector("pre.unknown-xml-block > code")?.textContent).toBe(
        `${protectedCloser}\n`,
      );
      expect(protectedDom.querySelector("h1")).toBeNull();

      // Blockquote and list contexts with rejected multi-tilde runs before unknown XML blocks.
      for (const singleTildeStrikethrough of [false, true]) {
        const quoted = "> Target: ~~~100\n> <policy>\n> # heading\n> </policy>\n> 200~~";
        const quotedDom = parseHTML(
          renderMarkdown(quoted, {
            renderUnknownXmlBlocksAsPreformatted: true,
            singleTildeStrikethrough,
          }),
        );
        expect(
          quotedDom.querySelector("blockquote pre.unknown-xml-block > code")?.textContent,
        ).toBe("<policy>\n# heading\n</policy>\n");
        expect(quotedDom.querySelector("h1")).toBeNull();
        expect(quotedDom.querySelector("del")).toBeNull();

        const listed = "- Target: ~~~100\n  <policy>\n  # heading\n  </policy>\n  200~~";
        const listedDom = parseHTML(
          renderMarkdown(listed, {
            renderUnknownXmlBlocksAsPreformatted: true,
            singleTildeStrikethrough,
          }),
        );
        expect(listedDom.querySelector("li pre.unknown-xml-block > code")?.textContent).toBe(
          "<policy>\n# heading\n</policy>\n",
        );
        expect(listedDom.querySelector("h1")).toBeNull();
        expect(listedDom.querySelector("del")).toBeNull();
      }
    });
  });

  describe("edge cases", () => {
    it("loads remote asset images with the configured origin and bearer token", async () => {
      localStorage.setItem("agentsview-server-url", "https://remote.example.test/agentsview");
      setAuthToken("secret");

      const fetchMock = vi.fn().mockResolvedValue(new Response("image", { status: 200 }));
      vi.stubGlobal("fetch", fetchMock);
      const createObjectURL = vi.fn().mockReturnValue("blob:asset");
      const originalCreateObjectURL = URL.createObjectURL;
      Object.defineProperty(URL, "createObjectURL", {
        configurable: true,
        value: createObjectURL,
      });

      try {
        const root = parseHTML(renderMarkdown("![Image](asset://abc.png)"));
        const image = root.querySelector("img")!;
        const handle = loadAssetImages(root);

        await vi.waitFor(() => expect(image.src).toBe("blob:asset"));

        const [requestURL, requestInit] = fetchMock.mock.calls[0]!;
        expect(requestURL).toBe("https://remote.example.test/agentsview/api/v1/assets/abc.png");
        expect(new Headers(requestInit?.headers).get("Authorization")).toBe("Bearer secret");
        handle.destroy();
        expect(createObjectURL).toHaveBeenCalledTimes(1);
      } finally {
        if (originalCreateObjectURL) {
          Object.defineProperty(URL, "createObjectURL", {
            configurable: true,
            value: originalCreateObjectURL,
          });
        } else {
          Reflect.deleteProperty(URL, "createObjectURL");
        }
      }
    });

    it("replaces a deleted asset image with the unavailable text", async () => {
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("", { status: 404 })));
      const root = parseHTML(renderMarkdown("![Image](asset://gone.png)"));
      const image = root.querySelector("img")!;
      const missing = vi.fn();
      image.addEventListener("assetmissing", missing);
      const handle = loadAssetImages(root);

      await vi.waitFor(() => expect(missing).toHaveBeenCalledTimes(1));

      expect(image.hasAttribute("src")).toBe(false);
      expect(image.alt).toBe("[image unavailable]");
      handle.destroy();
    });

    it("retries an asset image after an error other than not found", async () => {
      const fetchMock = vi.fn().mockRejectedValue(new TypeError("offline"));
      vi.stubGlobal("fetch", fetchMock);
      const root = parseHTML(renderMarkdown("![Image](asset://abc.png)"));
      const image = root.querySelector("img")!;
      const handle = loadAssetImages(root);

      await vi.waitFor(() => expect(image.dataset.agentsviewAsset).toBeUndefined());
      handle.update();
      await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));

      expect(image.hasAttribute("src")).toBe(true);
      expect(image.alt).toBe("Image");
      handle.destroy();
    });

    it("returns empty string for empty input", () => {
      expect(renderMarkdown("")).toBe("");
    });
  });
});
