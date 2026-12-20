-- Copy christmas/halloween/eurovision collection membership into associatedWith tags.
-- Skips tracks already about/associatedWith the festival; safe to re-run.
INSERT OR IGNORE INTO predicate(id) VALUES ('associatedWith');

INSERT INTO tag (trackid, predicateid, value, uri)
SELECT ct.trackid, 'associatedWith', 'Christmas', 'https://eolas.l42.eu/metadata/festival/1/'
FROM collection_track ct
WHERE ct.collectionslug = 'christmas'
  AND NOT EXISTS (SELECT 1 FROM tag t WHERE t.trackid = ct.trackid
                  AND t.predicateid IN ('associatedWith', 'about')
                  AND t.uri = 'https://eolas.l42.eu/metadata/festival/1/');

INSERT INTO tag (trackid, predicateid, value, uri)
SELECT ct.trackid, 'associatedWith', 'Hallowe''en', 'https://eolas.l42.eu/metadata/festival/2/'
FROM collection_track ct
WHERE ct.collectionslug = 'halloween'
  AND NOT EXISTS (SELECT 1 FROM tag t WHERE t.trackid = ct.trackid
                  AND t.predicateid IN ('associatedWith', 'about')
                  AND t.uri = 'https://eolas.l42.eu/metadata/festival/2/');

INSERT INTO tag (trackid, predicateid, value, uri)
SELECT ct.trackid, 'associatedWith', 'Eurovision Song Contest', 'https://eolas.l42.eu/metadata/festival/43/'
FROM collection_track ct
WHERE ct.collectionslug = 'eurovision'
  AND NOT EXISTS (SELECT 1 FROM tag t WHERE t.trackid = ct.trackid
                  AND t.predicateid IN ('associatedWith', 'about')
                  AND t.uri = 'https://eolas.l42.eu/metadata/festival/43/');
