Use when the person asks about the web shop: its parts, where it keeps what, and how a new version gets out.
True on 2026-12-22.

+ The web shop has two parts: the front page in TypeScript, and the service for orders in Go.
- Both run in the cluster, in the namespace shop. The database is PostgreSQL 16 in a namespace of its own, shop-data, and the orders are there.
- A new version goes out with `make ship` in ~/shop. It builds the image, loads it into the cluster, and waits for the new pods.
- Pictures are files in the volume shop-media, and not in the database.
- On 2026-12-22 it had 3 pods.
