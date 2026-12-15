# Lunanne Esports Platform

![Go Version](https://img.shields.io/badge/Go-1.22+-00ADD8?style=flat&logo=go)
![HTMX](https://img.shields.io/badge/Frontend-HTMX-3366CC?style=flat)
![License](https://img.shields.io/badge/License-MIT-green.svg)
![PRs Welcome](https://img.shields.io/badge/PRs-welcome-brightgreen.svg)

An open-source, full-featured esports tournament management platform built with **Go** and **HTMX**. Designed to run seamless competitive events for **Counter-Strike 2 (CS2)**, **Dota 2**, and **Mobile Legends: Bang Bang (MLBB)** with automated server integration, live scoreboards, draft systems, and community integrations.

---

## Key Features

- **Tournament & Bracket Engine:** Automated bracket generation, matchday scheduling, slot time management, and dynamic standings/rankings.
- **CS2 & MatchZy Integration:** Direct game server provisioning (connect), live match state webhooks via MatchZy, and automated series tracking.
- **Real-Time Scorebot & Live Hub:** Live kill-feed tracking (weapon-specific SVG assets included), live match overlays, and real-time viewer markers.
- **Interactive Map Veto:** Built-in map pick/ban system supporting standard competitive pools (Ancient, Anubis, Cache, Dust2, Inferno, Mirage, Nuke).
- **Player Draft & Team Management:** Captain-based player draft system, role assignments, spin-the-wheel utilities, roster locks, and smurf detection checks.
- **Ecosystem Integrations:**
  - **Steam API:** Player authentication, profile syncing, and SteamID verification.
  - **Discord & Telegram:** Automated match notifications, voice channel management, and bot alerts.
  - **SMS & Payments:** Registration fee verification via payment code matching (pay_codes) and SMS alerts.
- **Admin Dashboard:** Complete tournament control panel for managing registrations, overrides, rulesets, and server statuses.

---

## Tech Stack

- **Backend:** Go (Standard Library net/http + modular handlers)
- **Frontend:** Server-rendered HTML templates powered by **HTMX** (htmx.min.js) for reactive, SPA-like UX without heavy JS frameworks
- **Game Server Integration:** MatchZy webhooks & RCON/Server query protocols
- **Media & Assets:** Custom SVG weapon/map iconography, WebP assets, and custom typography

---

## Project Structure

- configs/ - Application & Telegram bot configurations
- handlers/ - HTTP handlers (bracket, draft, matchzy, scorebot, veto, steam, discord, etc.)
- media/ - Game icons (CS2, Dota 2, MLBB), map thumbnails, and CS2 weapon SVGs
- models/ - Database layer and core data structures
- payments/ - Payment code reconciliation and entry fee verification
- rules/ - Tournament rulesets and validation logic
- static/ - Static frontend assets (HTMX)
- templates/ - HTML views (admin, bracket, draft, hub, match, register, etc.)
- main.go - Application entry point

---

## Getting Started

### Prerequisites

- **Go** (1.21 or higher)
- **Git**
- *(Optional)* A CS2 dedicated server running the **MatchZy** plugin for automated match reporting
- API keys for Steam, Discord, and Telegram (depending on enabled integrations)

### Installation & Local Setup

1. Clone the repository:
   git clone https://github.com/LunanneTradingApp/esports.git
   cd esports

2. Configure environment variables:
   cp .env.example .env

3. Install Go dependencies:
   go mod download

4. Run the test suite:
   go test ./...

5. Start the server:
   go run main.go

   Open your browser and navigate to http://localhost:8080 (or the port configured in your .env).

---

## Contributing

Contributions are what make the open-source community an amazing place to learn, inspire, and create. Any contributions you make are **greatly appreciated**!

1. Fork the Project
2. Create your Feature Branch (git checkout -b feature/AmazingFeature)
3. Commit your Changes (git commit -m 'Add some AmazingFeature')
4. Push to the Branch (git push origin feature/AmazingFeature)
5. Open a Pull Request

Please make sure to run go test ./... before submitting a PR to ensure all existing tests pass.

---

## License

Distributed under the **MIT License**. See LICENSE for more information.
