CREATE TABLE publisher_catalog (owner TEXT PRIMARY KEY NOT NULL, seen INTEGER NOT NULL, source TEXT NOT NULL, cards TEXT NOT NULL);
--> statement-breakpoint
CREATE INDEX catalog_seen ON publisher_catalog(seen);
--> statement-breakpoint
CREATE INDEX catalog_source ON publisher_catalog(source);
