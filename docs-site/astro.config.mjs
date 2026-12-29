// @ts-check
import { defineConfig } from "astro/config";
import starlight from "@astrojs/starlight";
import { ExpressiveCodeTheme } from "@astrojs/starlight/expressive-code";
import starlightLinksValidator from "starlight-links-validator";
import { landingTokens, repo } from "./scripts/sync.mjs";
import { sections } from "./scripts/llms.mjs";

// The docs wear the landing page's design (site/index.html): its fonts, its ink, persimmon and ivory, its terminal.
// The tokens are read from the landing at build time, never copied (scripts/sync.mjs writes them to
// src/styles/landing.css for the stylesheets, and they colour the code blocks here).
const { vars: t, fonts } = landingTokens();

// Code blocks are the landing's terminal in both themes: ivory on the terminal's ink, persimmon for what you type or
// name (commands, keywords, keys), the good line's green for strings, the dim line's grey for comments and punctuation.
const terminal = new ExpressiveCodeTheme({
  name: "vesta-terminal",
  type: "dark",
  colors: {
    "editor.background": t["--terminal"],
    "editor.foreground": t["--ivory"],
    "editor.selectionBackground": t["--ink-line"],
    "editorGroupHeader.tabsBackground": t["--terminal"],
    "tab.activeBackground": t["--terminal"],
    "tab.activeForeground": t["--ivory"],
    "terminal.background": t["--terminal"],
    "terminal.foreground": t["--ivory"],
    "titleBar.activeBackground": t["--terminal"],
    "titleBar.activeForeground": t["--ivory"],
    focusBorder: t["--orange"],
  },
  tokenColors: [
    { scope: ["comment", "punctuation.definition.comment"], settings: { foreground: t["--terminal-dim"] } },
    { scope: ["string", "string.quoted", "markup.inline.raw"], settings: { foreground: t["--terminal-ok"] } },
    {
      scope: ["keyword", "storage", "entity.name.function", "support.function", "entity.name.command", "entity.name.tag",
        "support.type.property-name", "meta.object-literal.key", "variable.other.normal.shell", "punctuation.definition.variable"],
      settings: { foreground: t["--orange"] },
    },
    { scope: ["constant", "constant.numeric", "constant.language"], settings: { foreground: t["--ivory"] } },
    { scope: ["punctuation", "meta.brace", "keyword.operator"], settings: { foreground: t["--terminal-dim"] } },
  ],
});

// The docs are served under /docs on getvesta.app, next to the landing page in ../site (see scripts/assemble.mjs), so
// every URL carries the base and the build is plain static files for Cloudflare Pages.
export default defineConfig({
  site: "https://getvesta.app",
  base: "/docs",
  trailingSlash: "always",
  // The home page shows the landing's hero art from ../site/assets, read where it is rather than copied.
  vite: { server: { fs: { allow: [repo] } } },
  integrations: [
    starlight({
      title: "Vesta",
      description: "Documentation of Vesta, a control plane for local AI models on your own Hosts.",
      favicon: "/favicon.svg",
      social: [{ icon: "github", label: "GitHub", href: "https://github.com/vestahq/vesta" }],
      editLink: { baseUrl: undefined },
      lastUpdated: false,
      pagination: true,
      head: [
        { tag: "link", attrs: { rel: "preconnect", href: "https://fonts.googleapis.com" } },
        { tag: "link", attrs: { rel: "preconnect", href: "https://fonts.gstatic.com", crossorigin: true } },
        { tag: "link", attrs: { rel: "stylesheet", href: fonts } },
      ],
      components: { SiteTitle: "./src/components/SiteTitle.astro" },
      customCss: ["./src/styles/landing.css", "./src/styles/vesta.css"],
      expressiveCode: {
        themes: [terminal],
        useStarlightDarkModeSwitch: false,
        useStarlightUiThemeColors: false,
        styleOverrides: {
          borderRadius: "8px",
          borderColor: "var(--ink-line)",
          codeFontFamily: "var(--mono)",
          codeFontSize: "14px",
          codeLineHeight: "1.7",
          codePaddingBlock: "1.1rem",
          codePaddingInline: "1.25rem",
          uiFontFamily: "var(--body)",
          uiFontSize: "13px",
          uiFontWeight: "700",
          frames: {
            shadowColor: "transparent",
            frameBoxShadowCssValue: "none",
            editorTabBarBackground: "var(--terminal)",
            editorTabBarBorderBottomColor: "var(--ink-line)",
            editorActiveTabBackground: "var(--terminal)",
            editorActiveTabIndicatorTopColor: "transparent",
            editorActiveTabIndicatorBottomColor: "var(--orange)",
            terminalTitlebarBackground: "var(--terminal)",
            terminalTitlebarBorderBottomColor: "var(--ink-line)",
            terminalTitlebarDotsOpacity: "0",
            terminalTitlebarForeground: "var(--ivory)",
            inlineButtonForeground: "var(--ivory)",
            inlineButtonBorder: "var(--ink-line)",
            tooltipSuccessBackground: "var(--orange)",
            tooltipSuccessForeground: "var(--ink)",
          },
        },
      },
      plugins: [
        starlightLinksValidator({
          errorOnRelativeLinks: true,
          errorOnInvalidHashes: true,
          errorOnInconsistentLocale: false,
          exclude: ["/"], // the landing page, served at the site's root next to /docs (scripts/assemble.mjs)
        }),
      ],
      // The groups are scripts/llms.mjs's `sections`, which llms.txt lists in the same order.
      sidebar: sections.map((s) => ({ label: s.label, collapsed: s.optional, items: [{ autogenerate: { directory: s.dir } }] })),
    }),
  ],
});
