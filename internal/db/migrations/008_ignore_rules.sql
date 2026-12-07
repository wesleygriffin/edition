-- Keep the original rows and read state so removing a rule is reversible.
CREATE TABLE ignore_rules (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    phrase TEXT NOT NULL DEFAULT '',
    feed_id INTEGER REFERENCES feeds(id) ON DELETE CASCADE,
    article_id INTEGER UNIQUE REFERENCES articles(id) ON DELETE CASCADE,
    CHECK ((article_id IS NULL AND length(trim(phrase)) > 0)
        OR (article_id IS NOT NULL AND phrase = '' AND feed_id IS NULL))
);
CREATE UNIQUE INDEX ignore_phrase_scope ON ignore_rules(lower(phrase), coalesce(feed_id,0));

CREATE VIEW matching_ignored_articles AS
SELECT a.id FROM articles a
WHERE NOT a.is_saved AND EXISTS (
    SELECT 1 FROM ignore_rules r WHERE r.article_id = a.id OR
    (r.article_id IS NULL AND (r.feed_id IS NULL OR r.feed_id = a.feed_id)
     AND (instr(lower(a.title),lower(r.phrase)) OR instr(lower(a.url),lower(r.phrase))))
);

-- Materialize matches so reading and ranking never rescan every rule per row.
CREATE TABLE ignored_articles (id INTEGER PRIMARY KEY REFERENCES articles(id) ON DELETE CASCADE);
CREATE TRIGGER ignore_new AFTER INSERT ON articles BEGIN
    INSERT INTO ignored_articles SELECT id FROM matching_ignored_articles WHERE id = NEW.id;
END;
CREATE TRIGGER ignore_changed AFTER UPDATE OF title,url,feed_id,is_saved ON articles BEGIN
    -- Un-saving an exempt article can hide it on other devices.
    INSERT INTO app_settings(key,value,updated_at)
    SELECT 'ignore_changed','',strftime('%Y-%m-%dT%H:%M:%f000000Z','now')
    WHERE EXISTS (SELECT 1 FROM ignored_articles WHERE id=NEW.id)
       OR EXISTS (SELECT 1 FROM matching_ignored_articles WHERE id=NEW.id)
    ON CONFLICT(key) DO UPDATE SET updated_at=excluded.updated_at;
    DELETE FROM ignored_articles WHERE id = NEW.id;
    INSERT INTO ignored_articles SELECT id FROM matching_ignored_articles WHERE id = NEW.id;
END;

CREATE VIEW visible_articles AS SELECT * FROM articles WHERE id NOT IN (SELECT id FROM ignored_articles);
-- A cached overview can quote a hidden source. Show the remaining sources
-- individually until the rule is removed, preserving the original cluster.
CREATE VIEW hidden_clusters AS SELECT cluster_id AS id FROM story_cluster_articles
    WHERE article_id IN (SELECT id FROM ignored_articles);
CREATE VIEW visible_story_clusters AS SELECT * FROM story_clusters WHERE id NOT IN (SELECT id FROM hidden_clusters);
CREATE VIEW visible_story_cluster_articles AS SELECT * FROM story_cluster_articles WHERE cluster_id NOT IN (SELECT id FROM hidden_clusters);
CREATE VIEW visible_topics AS SELECT * FROM topics t WHERE t.source != 'auto' OR NOT EXISTS (
    SELECT 1 FROM ignore_rules r WHERE r.article_id IS NULL AND r.feed_id IS NULL AND instr(lower(t.name),lower(r.phrase))
);
