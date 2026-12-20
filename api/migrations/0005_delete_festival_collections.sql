-- Delete the christmas/halloween/eurovision collections; membership lives on as associatedWith tags (0004).
DELETE FROM collection_track WHERE collectionslug IN ('christmas', 'halloween', 'eurovision');
DELETE FROM collection WHERE slug IN ('christmas', 'halloween', 'eurovision');
