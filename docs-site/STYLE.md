# Docs style

How the aimux site reads and looks. Every user-facing change (a command, flag, setting, screen or service) updates the docs in this style in the same change. `python3 scripts/check_docs.py dist src/content/docs` checks links and guide style; CI runs it on every pull request.

## Where a change goes

- **A guide** (`src/content/docs/guides/<slug>.mdx`): one task or feature, read top to bottom. New features get a short section in the guide they belong to, or a new guide when they are a new task.
- **A reference page** (`src/content/docs/reference/<slug>.mdx`): every setting, endpoint, flag and edge case. Exact contracts, timings and limits go here, never into the guide.
- **The home page** (`src/pages/index.astro`): its copy is data at the top of the file. A new part or a feature worth a line gets an entry in `parts` or `tiles`; the hero changes only when the positioning does.
- **The README**: one row in "What's inside" and, for a common task, one row in "Common tasks". It links to the guide; it never repeats it.
- **The sidebar** (`astro.config.mjs`): a new guide goes in the group of what the reader wants to do (See and judge, Run agents, Go remote, Services, Extend); a new reference page goes under Reference.

## Guides

- About 450 words of prose at most; code blocks and tables do not count, but keep them short too.
- Shape: one or two sentences on what it is and why you would use it, a figure if one carries the idea, `## Start` or `## Set up` with at most three steps and the real commands, then two to five short sections whose headings say what the reader does ("Add Vertex AI or a gateway"), and last a link to the reference page.
- Paragraphs of at most three sentences. Tables only when they compare items on short attributes.
- Facts come from the code or `--help`, never from memory.

## Voice

- Plain words, second person, present tense: what the reader does and sees.
- Sell value, not features: say what the reader gets ("know which one broke the build"), then how.
- Leave out internals the reader does not act on (lock files, cache lifetimes, retry timings, package and function names).
- No em dashes, no `---` rules, no `>` blockquotes, no exclamation marks, no hype ("powerful", "seamless", "simply", "just"), no dates of when something was checked. Sentence-case headings.

## Figures

- A figure shows one idea. Each is a spec in `docs/illustrations/<name>.yaml`, rendered with the animated-figure engine in the site's two themes:

  ```sh
  figure.py render docs/illustrations/<name>.yaml --theme blog-dark  -o docs-site/public/figures/<name>.svg
  figure.py render docs/illustrations/<name>.yaml --theme blog-light -o docs-site/public/figures/<name>.light.svg
  ```

- Embed both; the theme toggle shows one:

  ```mdx
  <figure>
    <img class="only-dark" src="/figures/<name>.svg" alt="What the figure shows, in one sentence" />
    <img class="only-light" src="/figures/<name>.light.svg" alt="" />
  </figure>
  ```

- The README uses the light SVG only (`docs/assets/<name>.light.svg`), since GitHub does not follow its own theme in an image.
- Change the spec and render again; never edit an SVG by hand. Labels come from the code.
- Screenshots are real frames from the seeded demo, never mock-ups. Re-record `docs/assets/demo.gif` when a change shows in it, and copy it to `public/demo.gif`.

## Look

- One theme, in `src/styles/custom.css` and the home page: graphite surfaces, Geist and Geist Mono, hairline borders, red only for the one primary action, links and the current page. No new colors, gradients, glows, shadows or uppercase labels.

## Before you push

```sh
cd docs-site && npm run build && python3 scripts/check_docs.py dist src/content/docs
```

Then look at the page you changed, in both themes and at a phone's width.
