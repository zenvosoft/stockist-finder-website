# Stockist Finder Website

A public website where consumers type their town or postcode and see the nearest shops that sell a brand. With a back office for the shop list. For brands that sell through independent shops, pharmacies, garden centres, bars and other stockists.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests and by an automated run
through its pages, forms, file import and API with test data. It has not been used in production.

## Features

- **Search by town or postcode**, with distance, product and radius. It accepts Köln, Koeln and KOLN, and asks when a name is not clear.
- **Works without JavaScript.** A short script adds one button, “Use my position”, where the browser allows it.
- **Fast**: a page is one small file with its styles inside. On the test machine a search over 5,000 shops and 30,000 places took about 15 ms.
- **Nothing from other servers**: no map tiles, no fonts, no trackers, and no cookie for visitors. A shop page has a plain link to OpenStreetMap.
- **Readable by search engines**: a page for every shop and town, titles and descriptions, canonical addresses, sitemap, robots.txt, and structured data with address, position and opening hours.
- **Shops** with address, hours, phone, website, products, and a public note. Drafts and closed shops are hidden. Online shops have their own list.
- **Shops without a position** use the middle of their postcode, and the website says “about”.
- **Messages**: visitors report missing or closed shops. A manager checks them, and they are erased after a time you choose.
- **Demand report**: places that people searched and found no shop near.
- **Reminder** to confirm each shop again after a year or another time.
- **CSV import and export** of shops and places, and a JSON API.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8145 and enter the setup code printed in the terminal. Visitors start at `/`, staff sign in at `/login`.

| Variable | Default | Meaning |
|---|---|---|
| `SITE_NAME` | `Stockist Finder` | name of your brand, on every page |
| `SITE_COLOR` | `#9d174d` | colour of the brand; dark enough for white text on it |
| `ADDR` | `127.0.0.1:8145` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

## Set up the website

1. Sign in and enter the public address under Settings, such as `https://shops.example.com`. Search engines get it in every page.
2. Import the places with their positions.
3. Add your products, if not every shop sells all of them.
4. Import or add the shops and make them live.
5. Put a web server with HTTPS and compression in front, and give the address `/sitemap.xml` to the search engines.

## Where the coordinates come from

The application contains no coordinates and fetches none. It uses only what you enter or import, in decimal degrees (WGS 84).

**Places** are the towns and postcodes that a visitor can type. Two ways to fill them:

- The postcode files of GeoNames, one text file for each country, from https://download.geonames.org/export/zip/. Import the text file from the ZIP as it is. When this was written, their licence was Creative Commons Attribution 4.0, which asks you to name the source: enter it under Settings, and it appears at the bottom of the website. Check the licence and the quality for your country yourself. A file may have up to 10 MB.
- Your own CSV, for example from a statistics office or a land survey:

      name,lat,lon,postcode,region,country
      Berlin,52.5323,13.3846,10115,Berlin,DE

**Shops** can have their own exact position. Read it from a map or a GPS device and enter it, or import it. Not every map service allows you to store its coordinates: read its terms. Without a position the application takes the middle of the postcode, then of the town, with the same country code in both lists.

## Import shops

    code,name,street,postcode,town,region,country,hours,lat,lon,products,status
    S-100,Tea Corner,Main Street 1,10115,Berlin,Berlin,DE,Mo-Fr 09:00-18:00 / Sa 10:00-14:00,52.53,13.38,GREEN BLACK,live

Other columns are phone, web, note, online (yes or no) and verified (a date). Only code is needed for a known shop, and empty cells change nothing. The export has the same columns.

## Rules and formulas

- Distance is the shortest way over the surface of the earth by the haversine formula, with a mean radius of 6371.0088 km: h = sin²(Δlat ÷ 2) + cos(lat1) × cos(lat2) × sin²(Δlon ÷ 2), distance = 2 × radius × asin(√h). One mile is 1.609344 km. It is a straight line and not a route.
- A town with several postcodes is searched from the middle of all of them.
- A full name or postcode wins over the beginning of a name. The beginning needs three letters.
- If no shop is within the radius, the three nearest are shown.
- A live shop needs a street and a town. An online shop needs a web address.
- Only opening hours such as `Mo-Fr 09:00-18:00` go to the search engines. Any other line is only shown.
- Search results are marked “noindex”. Pages of shops and towns are open to search engines.
- Public pages may stay in a browser or proxy for five minutes, except those made from the position of a visitor.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Overview | `/dashboard` | Reader |
| Shops | `/shops` | Reader |
| Messages | `/messages` | Shop editor |
| Demand | `/demand` | Reader |
| Products | `/products` | Reader |
| Places | `/places` | Reader |
| Settings | `/settings` | Site manager |
| View the website | `/stores` | Reader |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Visitor, without sign-in | search, see live shops, send a message |
| Reader | see shops, places, products and the demand report |
| Shop editor | also shops, places, imports and messages |
| Site manager | also products, settings and erasing shops |
| Administrator | also users, API tokens, audit trail, backup |

## Personal data

- Searches are counted by month and place, without the visitor and without the typed text.
- A position from the browser is rounded to two decimals before it is sent, and not stored. It is part of the page address, so a web server in front of the application may write it to its log.
- A message holds its text and an optional e-mail address. It is erased after the days in the settings, or at once with “Erase message”, also from the files on disk. Backups you made earlier still hold it.
- A shop can be erased with its messages, for example when it carries the name of a person.
- The page Privacy tells visitors this. Add your own text, and have it checked for your country.

## API

Create a token under API tokens.

    TOKEN=...
    BASE=http://127.0.0.1:8145/api/v1

    # all live shops
    curl $BASE/shops -H "Authorization: Bearer $TOKEN"

    # the 20 nearest shops to a place, or to a position with near=52.52,13.40
    curl "$BASE/nearest?q=10115" -H "Authorization: Bearer $TOKEN"

    # add and change shops with the CSV of the import (shop editor token)
    curl $BASE/shops -H "Authorization: Bearer $TOKEN" --data-binary @shops.csv

An error has the status 422 and a sentence in `error`.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/shops` | Reader |
| GET | `/api/v1/nearest` | Reader |
| POST | `/api/v1/shops` | Shop editor |
<!-- /endpoints -->

## Limits

- No map on the pages, no routes and no travel times.
- The website is in English. The texts are in `ui/templates`.
- It does not know the stock of a shop.
- Spam is limited by a hidden field and by 10 messages an hour from one connection. Behind a proxy all visitors share one connection, so limit requests there as well.
- The page with all towns grows with your list: about 100 KB for 1,000 towns before compression.
- No e-mail: answer visitors from your own mailbox.
- Good data for search engines does not promise a place in their results.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
