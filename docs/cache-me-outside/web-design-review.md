# Web design review

The console and marketing site in `web/` must not look AI-built. Before a UI change ships, review the running app (desktop 1440 and mobile 390, light and dark) against this list. It comes from the Unslop review of 2026-12-13.

## Checklist

- Brand font: shipped with the site (`web/public/fonts`, SIL OFL 1.1, licence in `LICENSES/`). Never name a font in the stack that visitors may not have.
- No glow. Dark surfaces (the sign-in wallpaper) take flat dark shadows; the light-theme neumorphic highlight reads as a white halo there.
- Labels are sentence case. No uppercase tracked labels.
- Weights 400 to 600. No 700 or heavier.
- No hard line breaks in headlines; use `text-wrap: balance`.
- Plural-safe copy ("1 sample", "2 samples"). No exclamation marks, hype words or emoji as icons.
- Screen-reader-only elements inside scroll containers need a positioned container, or they widen the page.
- A denied or empty state is laid out like any other page, never a collapsed column.
- At 390 px, `document.documentElement.scrollWidth - clientWidth` is 0 on every public, auth, console and admin page.
- Approved standards win over the review: the neumorphic soft UI, the cinematic sign-in wallpaper, the animated 404 and the shredder delete are kept.
