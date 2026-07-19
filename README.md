# Hold

A tool to track multiple git repositories in a single interface.
Hold reads directly from local `.git` folders — no network, no daemons,
just raw git data.

## Decisions

### Tech Stack
- **Backend:** Odin + laytan/odin-http (HTTP/1.1 server)
- **Frontend:** Astro (SSR) + vanilla HTML/CSS/JS
- **Git data:** Custom `.git` parser (no libgit2, no git CLI)
- **Deployment:** Separately deployable frontend and backend

### Architecture
- Split panel layout: sidebar (repo list) + content area
- Backend serves JSON API, frontend fetches via HTTP
- CORS enabled for cross-origin deployment

### Repo Management
- Repos identified by folder name
- Added by path via backend-powered directory browser
- Config persistence: both backend config file AND frontend API

### Git Data
- Reads only from local `.git` folders
- Everything `.git` provides is a reviewable metric

## API Endpoints

| Method | Route | Description |
|--------|-------|-------------|
| GET | /api/repos | List all repos with summary |
| GET | /api/repos/:name | Repo detail |
| GET | /api/repos/:name/changes | File changes |
| GET | /api/repos/:name/log | Commit history |
| GET | /api/repos/:name/branches | Branch list |
| GET | /api/repos/:name/stashes | Stash list |
| POST | /api/repos | Add repo |
| DELETE | /api/repos/:name | Remove repo |
| GET | /api/browse?path=... | Directory browser |

## .git Parsing

Files parsed:
- HEAD, refs/heads/*, packed-refs (current state)
- config (remotes, branch tracking)
- index (staged files)
- objects/ (commits, trees, blobs)
- objects/pack/ (packed objects)
- logs/HEAD (reflog, stash info)

## Deferred 
- Dashboard content and layout
- Specific metrics displayed on overview
