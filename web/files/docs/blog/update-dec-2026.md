+++
title = "Foragd December 2026 Update"
page_title = "Foragd RSS/Atom/JSON Feed Reader - December 2026 Update"
description = "A quick summary of updates to Foragd for December 2026"
created_at = "2026-12-15"
updated_at = "2026-12-15"
image = "/images/logo-vertical-light.webp"
author = "Joshua Rich"
slug = "update-dec-2026"
+++

A quick update post summarizing the updates in [Foragd](https://foragd.app) for November and December 2026. I missed
getting an update out in November, so this is a two-month update for the end of the year. It's a bit lighter than usual,
as the bulk of my time has been spent with a backend migration. Now that's complete, I hope to get back to fixing more
issues and implementing new features.

**UX & UI Improvements:**

- **Feedback:** A few more places in the UI have some subtle feedback when an action is taking some time, so you know
  something is happening.
- **Scroll Position Fixes:** The app should be better at preserving scroll position when navigating back to a previous
  page.
- **Crispy Fonts**: Font rendering has been tweaked and they should now be more crisp, no matter which font you choose.

**Backend Improvements:**

- The biggest change over the last two months has been a backend migration from Elasticsearch to Opensearch. This has
  helped reduce costs to run Foragd and opens some more features that I intend to implement.
- I've spent a lot of time pouring over OTEL traces of the app. These allow me to see which functions and actions can be
  slow and need improvement. You should see some speed ups from that work in the app.
- A potential bug in the backend was stopping feeds from updating under certain conditions. That has now been fixed.

**Links:**

- [Full Changelog](https://foragd.app/changelog)

*Foragd is made with handcrafted code. If you have any questions, feedback, or feature requests, [contact
me!](https://foragd.app/contact).*
