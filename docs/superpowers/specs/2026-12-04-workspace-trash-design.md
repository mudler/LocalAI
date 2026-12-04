# Load workspace Trash on demand

Opening Files, changing folders and refreshing a visible folder must request the directory without fetching Trash. Show the Trash tab without a count until a count is known. Opening Trash loads its entries and totals with its own loading, error and retry state. A late or failed Trash response must not blank Files. Refresh Trash after a restore or purge when visible.

For SQL stores, calculate Trash sizes from a consistent read snapshot without updating or locking the workspace revision row. Keep permission checks, totals, and the revision lock for actual purges. Do not change retention or delete anything automatically.

Regression checks: browse and refresh Files while the Trash endpoint is stalled or fails; assert no Trash GET until the tab opens. Check that opening Trash still shows recoverable entries and sizes. In PostgreSQL hold the revision writer lock and verify a dry-run count completes before the writer releases it; keep real-purge serialization and restore/purge tests green.
