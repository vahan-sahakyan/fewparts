Use when the person asks what gets copied for safety, where to, and how to get it back.
True on 2026-12-27.

- Every night at 03:00, the memory of the assistant goes to ~/backups. The newest 7 copies stay.
- The database of the shop is dumped on Sundays into ~/backups/shop. `make restore` in ~/shop plays back the newest one.
- Pictures of the shop are not copied anywhere.
- It was tried for the last time on 2026-12-06, and worked.
