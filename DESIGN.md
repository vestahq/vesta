---
name: Vesta web UI
description: The Basalt-style instrument panel for your Hosts' GPUs, models and Fleet.
colors:
  persimmon: "#ff7a2e"
  persimmon-fill: "#fd5b08"
  steady-green: "#4cd38a"
  caution-amber: "#f6bd3b"
  fault-red: "#ff6a5c"
  instrument-black: "#070b14"
  panel-graphite: "#0d1322"
  readout-white: "#f4efe2"
  secondary-ink: "#cbc7bb"
  muted-ink: "#9aa1b0"
  meta-ink: "#828a9a"
  cta-fill: "#fd5b08"
  cta-ink: "#0a0f1c"
  cta-chalk: "hsla(0 0% 100% / 0.815)"
typography:
  display:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, system-ui, Roboto, sans-serif"
    fontSize: "24px"
    fontWeight: 600
    lineHeight: 1.2
    letterSpacing: "0"
    fontFeature: "tnum"
  headline:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, system-ui, Roboto, sans-serif"
    fontSize: "20px"
    fontWeight: 600
    lineHeight: 1.3
    letterSpacing: "0"
  title:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, system-ui, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 600
    lineHeight: 1.45
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, system-ui, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 500
    lineHeight: 1.45
    letterSpacing: "0.2px"
  label:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, system-ui, Roboto, sans-serif"
    fontSize: "12px"
    fontWeight: 600
    lineHeight: 1.45
    letterSpacing: "0.4px"
  mono:
    fontFamily: "ui-monospace, SF Mono, Menlo, Consolas, monospace"
    fontSize: "12px"
    fontWeight: 400
    lineHeight: 1.65
    letterSpacing: "0"
rounded:
  sm: "6px"
  md: "12px"
  pill: "9999px"
spacing:
  "1": "4px"
  "2": "8px"
  "3": "12px"
  "4": "16px"
  "6": "24px"
components:
  button:
    backgroundColor: "{colors.panel-graphite}"
    textColor: "{colors.readout-white}"
    typography: "{typography.body}"
    rounded: "{rounded.sm}"
    padding: "0 16px"
    height: "44px"
  button-primary:
    backgroundColor: "{colors.cta-chalk}"
    textColor: "{colors.cta-ink}"
    typography: "{typography.body}"
    rounded: "{rounded.sm}"
    padding: "0 16px"
    height: "44px"
  button-cta:
    backgroundColor: "{colors.cta-chalk}"
    textColor: "{colors.cta-ink}"
    rounded: "{rounded.pill}"
    height: "48px"
    width: "100%"
  segmented-option:
    textColor: "{colors.muted-ink}"
    typography: "{typography.body}"
    rounded: "7px"
    padding: "0 14px"
    height: "44px"
  segmented-option-selected:
    textColor: "{colors.readout-white}"
  tag:
    textColor: "{colors.secondary-ink}"
    typography: "{typography.label}"
    rounded: "{rounded.sm}"
    padding: "2px 8px"
  tag-need:
    textColor: "{colors.readout-white}"
    rounded: "{rounded.sm}"
    padding: "2px 8px"
  card:
    backgroundColor: "{colors.panel-graphite}"
    rounded: "{rounded.md}"
    padding: "16px"
  input:
    backgroundColor: "{colors.instrument-black}"
    textColor: "{colors.readout-white}"
    rounded: "{rounded.sm}"
    padding: "0 10px"
    height: "44px"
---

# Design System: Vesta web UI

## 1. Overview

**Creative North Star: "The Instrument Panel"**

The Vesta web UI is an instrument panel for a few GPU Hosts at home. It is read more than it is used: a glance from
the couch, on a Steam Deck or a phone, has to answer what holds the card, how full it is, how fast the last requests
ran, and whether that other model can run here. Every surface is a gauge or a control, and every number on it says
where it came from (measured by Vesta, a lab proof, an estimate). Detail sits one tap away, never in the way.

The panel is dense but quiet, like btop or nvtop, and exact like Linear. It is dark by default on near-black graphite
and follows the system into a light mode with the same structure. Color is spent on meaning: one persimmon orange for
signal (live, measured, focus, changed), and amber, red and green only for state. It explicitly rejects marketing
chrome in the app (hero sections, banners of logos, illustrations, onboarding fluff), hype words, fake proof, the SaaS
hero-metric layout and identical card grids, as PRODUCT.md says.

Layout is a sidebar of state and actions (Host, VRAM meter, Deployments, Free the GPU) beside a main column of charts
and tables, centred at 1440 px in every view, so the sidebar does not move when the view changes. Under 860 px the sidebar stacks on top;
under 560 px readouts collapse to two columns. Motion is limited to state changes (150 ms, 200 ms on
`cubic-bezier(0.2, 0, 0, 1)`) and stops entirely under `prefers-reduced-motion`.

**Key Characteristics:**
- Glanceable numbers: tabular figures, a 24 px readout for the one number that matters on a panel.
- One signal color; state colors only where state is.
- Flat panels separated by 1 px rings and tonal steps, no floating shadows.
- 44 px touch targets everywhere; nothing hidden behind hover.
- Mono for anything copied from or into a shell: commands, argv, recipe ids.

## 2. Colors

A near-black, ink-tinted palette (ivory and ink in light mode) with one persimmon signal and three state lamps. Direction B (Basalt) of the r4bk redesign: mono uppercase labels, heavy display titles, large persimmon figures for the numbers that matter, open sections divided by hairlines over faint contour lines (docs/design/ui-redesign).

### Primary
- **Persimmon** (#ff7a2e text, #fd5b08 fill; #b23c00 in light mode): the signal. The live and measured dots, the focus ring (at 35 % alpha), links, a field
  whose value differs from its default, highlighted argv tokens, the model's share of the VRAM meter. Never a fill for
  large areas.

### Secondary
- **Steady Green** (#4cd38a): ready and ok. The live dot when the stream is connected, a ready Deployment.
- **Caution Amber** (#f6bd3b): needs attention, not failure. A game holding the GPU, "Needs 55 GiB RAM, has 31",
  "Not installed", a sub-4-bit quantization mark. Used as a 9 % tint with a 28 % outline, text stays Readout White.
- **Fault Red** (#ff6a5c): failed. A failed Deployment, a request that errored, an invalid field. Used as a 10 % tint
  behind the reason, or as text color on the outcome.

### Neutral
- **Instrument Black** (#070b14): the page background and the inside of inputs and argv blocks.
- **Panel Graphite** (#0d1322): menus, tooltips and the boxes that stay boxes (a message that replaces a view, the pairing card).
- **Readout White** (#f4efe2): primary text and values.
- **Secondary Ink** (#cbc7bb): supporting text, tag text, table cells.
- **Muted Ink** (#9aa1b0): labels, units, legends, inactive segment options.
- **Meta Ink** (#828a9a): the least important text, the idle dot.
- **CTA Fill** (#fd5b08) on **CTA Ink** (#0a0f1c): the one primary action of a panel (Free the GPU, Start,
  Save Draft).
- Hairlines are ivory at 12 % (borders), 7 % (soft dividers), 20 % (button lines) and 6 % (chart grid); tints are
  ivory at 4 % (rest) and 8 % (hover, selected).

In light mode the same roles map to OKLCH equivalents: background ivory `#f6f0df`, surface `#fffdf6`, text ink `#071d46`, hairlines ink at 9-28 %, signal and CTA fill `#b23c00`
with ivory text.

Chart series (never orange): teal `#3bbfb4` and sand `#dcc79a` first, then magenta `#ec5fa0`, violet `#9d8dff` and olive
`#a8b860`, and a muted grey `#5f6779` for "other processes" (light mode: `#0f8077`, `#a07a2c`, `#c2306f`, `#5a49d6`, `#66751f`, `#9097a6`). A model's color is the same in every
view and on every Host.

### Named Rules
**The One Signal Rule.** Persimmon is the only hue that means "look here". If two unrelated things on a panel are
orange, one of them is wrong. Model colors are never orange.

**The Lamp Rule.** Green, amber and red are state lamps, never decoration. Each appears with text or a shape that says
the same thing; color alone never carries state.

## 3. Typography

**Display Font:** system UI (-apple-system, Segoe UI, Roboto)
**Body Font:** system UI, same stack
**Label/Mono Font:** ui-monospace (SF Mono, Menlo, Consolas)

**Character:** The platform's own sans, set at a firm 500 weight with a hair of tracking, reads like a well-made
system utility; mono appears only where text is literally a command.

### Hierarchy
- **Display** (600, 24px, 1.2): the one headline number of a panel, such as "20.4 / 32.0 GiB" on the VRAM meter, with
  its unit in a 14 px Muted Ink `small`.
- **Headline** (600, 20px, 1.3): the app name in the sidebar, view titles, a model's name on its page.
- **Title** (600, 15px): a Deployment's alias on its card; panel headings at 16 px.
- **Body** (500, 14px, 1.45, 0.2px tracking): everything else; prose blocks cap at 82ch.
- **Label** (600, 12px or 11px, 0.4px tracking, uppercase): table headers and section labels. Never
  lowercase-and-bold for the same job.
- **Readout key** (500, 12px, muted, as written): the name above a readout's number, in every view. A key can be a
  model's alias, which upper case would change, so none is set in capitals.
- **Mono** (400, 12px, 1.65): argv, recipe and launch ids, `vesta` commands.

### Named Rules
**The Tabular Rule.** Every number that can change sits in tabular figures (`font-variant-numeric: tabular-nums`), so a
live readout never jitters.

**The Literal Rule.** Mono means "this is exactly what you would type or what ran". Do not set prose or labels in mono
for flavour.

## 4. Elevation

Flat. Depth comes from tonal steps (Instrument Black page, Panel Graphite card, white tints for hover and selected) and
from 1 px rings, not from cast shadows. The only shadow-like values are a hairline ring around cards, a lifted inset
highlight on buttons and the selected segment, and the focus ring.

### Shadow Vocabulary
- **Ring** (`box-shadow: rgb(27, 28, 30) 0 0 0 1px, rgb(7, 8, 10) 0 0 0 1px inset`): cards, panels, the segmented
  control, tooltips.
- **Raised** (`box-shadow: rgba(255,255,255,.05) 0 1px 0 0 inset, rgba(0,0,0,.28) 0 1.189px 2.377px, 0 0 0 1px
  rgba(255,255,255,.06)`): buttons and the selected segment, the only things that look pressable.
- **Focus** (`box-shadow: 0 0 0 3px hsla(202, 100%, 67%, .35)`): keyboard focus on every control.

### Named Rules
**The Flat Panel Rule.** Surfaces are flat at rest. If something casts a visible shadow onto the page, it is floating,
and nothing in an instrument panel floats except a tooltip.

## 5. Components

### Buttons
Tactile and sure: 44 px tall, square-shouldered, never decorative.
- **Shape:** gently rounded (6px); the panel's single call to action is a full-width pill (9999px, 48px tall).
- **Default:** white tint at 3.5 % on Panel Graphite, a 10 % hairline, Readout White text at 600, the Raised shadow.
  Minimum 88 × 44 px (64 px wide for the small variant).
- **Primary:** CTA Chalk fill with CTA Ink text, no border. One per panel: Start, Save Draft.
- **Call to action:** the full-width CTA Chalk pill, 16 px text, for Free the GPU and Release the GPU.
- **Quiet:** transparent until hovered; for secondary actions in dense rows and panel heads (Edit, Delete, Close,
  Reset all).
- **Hover / Focus / Active:** hover raises the tint to 8 %; keyboard focus adds the Focus ring; active presses down
  1 px; disabled drops to 45 % opacity with no press.

### Segmented control
- **Style:** a Panel Graphite track (3 px padding, 10px corners, Ring) holding 44 px options in Muted Ink.
- **State:** the selected option gets the 8 % tint, Readout White text and the Raised shadow. Used for the view switch
  (Telemetry / Models), time windows (1 h / 24 h / 7 d) and sorts (Smartest / Fastest / Most used).

### Chips (tags)
- **Style:** 12 px Secondary Ink text on a 3.5 % tint with a 1 px inset hairline, 6px corners, 2 × 8 px padding:
  context length, engine, vision, quantization.
- **Variants:** an Alias tag gets the 8 % tint and Readout White; a Draft tag is a dashed outline with no fill; a
  "Needs …" or "Not installed" tag is Caution Amber at 9 % with a 28 % outline and keeps its full reason in the title.

### Cards / Containers
- **Corner Style:** 12px.
- **Background:** Panel Graphite.
- **Shadow Strategy:** Ring only (see Elevation).
- **Border:** 1 px white at 6 %.
- **Internal Padding:** 16 px; Deployment cards 14 / 16 / 16 px with a footer divided by a 4 % hairline.
- Cards hold one Deployment, one chart, one table or one form. Never a card inside a card; readouts inside a panel are
  a tinted strip (3.5 %, 10px corners), not another card.

### Inputs / Fields
- **Style:** Instrument Black well, 1 px white-at-10 % line, 6px corners, 44 px tall, 13 px text, unit in Muted Ink
  at the right edge.
- **Focus:** the line turns Persimmon and the Focus ring appears.
- **Changed:** a field whose value differs from the profile default keeps a Persimmon line, shows a 6 px orange dot
  and the default underneath, with a reset button.
- **Error / Disabled:** invalid fields take a Fault Red line and a red-tinted focus ring.

### Navigation
- **Style:** a top bar with the Host switcher (Host name and a DEV / peer badge), then the segmented view switch. The
  sidebar header carries the small mark and "Vesta", the Host and a live indicator (dot plus "Live · 0 s").
- **States:** the Host switcher lists Fleet first, then each Host with an up or down dot; a peer that does not answer
  says so in words.
- **Mobile:** below 860 px the sidebar stacks above the main column; the top bar wraps.

### VRAM Meter (signature)
The one gauge every view keeps in sight: a 24 px "used / total GiB" readout over a 10 px pill bar split into the
model's share (its series color) and other processes (muted grey) on a 3.5 % track, with a legend of each segment in
GiB and the free remainder. Widths animate over 200 ms when a model loads or a game takes the card.

### Charts
Every chart answers one plain question, and its heading is that question. One component draws them for a Host and for the
Fleet (`activity.js`).
- **Shape:** time in at most a hundred bars for what a card did; a median line over a band of the middle half for what
  answers did. Never a cloud of dots, never a log axis.
- **Words first:** the GPU chart opens with its answer as a sentence at 17 px; the numbers follow it.
- **Told apart twice:** a model has its colour and, in a stack, a pattern (plain for the busiest, hatched for the others); a
  Host on the trends has a shape. "Outside Vesta" is always hatched grey.
- **Honest gaps:** no samples is a hatched column, idle is a line on the floor, a bucket with no answer breaks the line.
- **Picking:** one crosshair through every chart; a press picks, a drag zooms, and the bar over the charts says what is picked
  with the way back in Persimmon. What is not picked fades, it does not vanish.

## 6. Do's and Don'ts

### Do:
- **Do** give every number its source in words or with the measured dot (filled Persimmon) or lab ring (hollow
  Muted Ink outline).
- **Do** keep every interactive target at least 44 × 44 px, including table actions and chip-sized buttons.
- **Do** make every tooltip reachable by tap as well as hover; on the charts, a tap picks the bar and lists its requests.
- **Do** say why a recipe cannot run in its tag ("Needs 4096 GiB RAM, has 31.3", "Not installed") and keep the full
  verdict and the `vesta` command in its title.
- **Do** use tabular figures for anything that updates live.
- **Do** keep the same model color across Telemetry, Models and Fleet, on every Host.
- **Do** show games taking the GPU and failed starts as plain states (amber banner, red reason), never as alarms.

### Don't:
- **Don't** add marketing chrome in the app: hero sections, logo walls, illustrations, onboarding fluff. The small mark
  in the sidebar header and the favicon are the only places the logo appears (section 7).
- **Don't** write hype words: "revolutionary", "seamless", "unleash", "supercharge".
- **Don't** show fake proof: invented numbers, testimonials, logos, star counts, pricing.
- **Don't** use the SaaS hero-metric layout: a row of unrelated big numbers with a gradient accent. A large figure is for
  the one measured number of a section, with its source line.
- **Don't** lay out identical card grids; the Models list is a ranked list, not a wall of tiles.
- **Don't** put information only behind hover.
- **Don't** spend Persimmon on decoration, or use a second accent hue. The faint contour lines behind the page are the one
  decorative use, at under 10 % opacity.
- **Don't** cast shadows to separate panels; if a panel needs separating, use the Ring or a tonal step.
- **Don't** use a colored `border-left` stripe on cards, rows or banners; banners are full tinted boxes with a full
  outline.
- **Don't** let color alone say a state: every lamp has a word next to it.

## 7. Logo

The mark is a chip with a hearth flame: a rounded square die with eight pins (two per side) and a flame cut out of it.
Direction B ("chip hearth"). Files: `brand/` is the source (`vesta-mark.svg`, `vesta-mark-small.svg`, `vesta-lockup.svg`,
`vesta-avatar.svg`, `favicon.svg`, `vesta-avatar-512.png`); `site/assets/brand/` carries the copies the landing page
serves, `docs-site` takes the lockup and favicon from `brand/` and the web UI embeds `internal/ui/assets/favicon.svg`.
`scripts/check.sh` fails when a copy differs from `brand/`.

- **Mark** (`vesta-mark.svg`): one color, `currentColor`. Use it from 25 px up.
- **Small mark** (`vesta-mark-small.svg`): at 24 px and below, and in the favicon, use this one. A solid chip with a larger
  flame cut out and only two pins on top and two on the bottom (no side pins, which read as a gear at this size), so it
  holds at 16 px. Never scale the full mark
  down to 24 px or less.
- **Lockup** (`vesta-lockup.svg`): the mark and the Vesta wordmark in Zilla Slab 700, outlined to paths (no font load).
  It is the landing and docs header. In the web UI the sidebar uses the small mark in Persimmon beside the lowercase
  title; the web UI does not carry the lockup.
- **Clear space:** a quarter of the mark's height (16 px on the 64 px grid) on every side; no
  text, edge or other mark inside it. Minimum lockup height 32 px.
- **Colors:** Ink `#071d46` on Ivory `#f6f0df` or on Persimmon `#fd5b08` (the landing); Persimmon `#ff7a2e` on the web
  UI's graphite and on Ink; Ivory on Ink. The avatar is Ink on Persimmon. The favicon is Ink and turns Persimmon
  (`#ff7a2e`) under `prefers-color-scheme: dark`. Never recolour to anything else, outline, gradient or shadow it.
- **Avatar:** `vesta-avatar.svg` and `vesta-avatar-512.png` (the GitHub organization picture): the mark at 69 % of the
  square, centred, on solid Persimmon.
