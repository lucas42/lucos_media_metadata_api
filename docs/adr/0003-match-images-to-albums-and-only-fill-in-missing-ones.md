# ADR-0003: This API matches images to albums, and imports only fill in missing ones

**Date:** 2026-12-28
**Discussion:** [lucas42/lucos_media_metadata_api#383](https://github.com/lucas42/lucos_media_metadata_api/issues/383), and [lucas42/lucos_media_import#243](https://github.com/lucas42/lucos_media_import/issues/243#issuecomment-8151214317) for how a track's `img` is set
**Amends:** `lucos_images` [ADR-0001](https://github.com/lucas42/lucos_images/blob/main/docs/adr/0001-a-service-for-storing-and-serving-images.md), section 10

## Context

`lucos_images` ADR-0001 describes how images of music get from the music library to this API. Section 10 gives `lucos_media_import` two jobs that turned out to be a problem:

- **Matching each folder's cover to an album.** It would have to read which tracks are on each album from this API, every week. lucas42 wants [ongoing imports to have write-only access](https://github.com/lucas42/lucos_media_import/pull/248#issuecomment-8149449267), so that they rely on idempotent requests, and not on checking first and then updating.
- **Making images match the library on every scan**, by replacing or removing whatever was there. That would undo any image set by another system, every week.

## Decision

1. **`lucos_media_import` only has write access to this API** (`media-metadata:write`) for its ongoing imports. One-off scripts may be given read access temporarily.

2. **This API matches images to albums.** `PUT /v3/albums/image` takes one image and a list of tracks. The image belongs to an album if more than half of the listed tracks are on that album, and more than half of that album's tracks are listed. No other album is changed.

3. **Tracks are identified by their fingerprints**, not their URLs, so a match doesn't depend on where files are kept.

4. **The interface doesn't mention folders or files.** Reading from a filesystem is only `lucos_media_import`'s concern, and the API should make sense to a client that doesn't.

5. **`lucos_media_import` only fills in missing images, and never replaces or removes one.** It sends `If-None-Match: *` when it sets an album's image. A track's `img` is sent with its other tags, in a request that already has that header.

6. **Each image is sent on its own, during the scan.** `lucos_media_import` sends a folder's cover once it has scanned the tracks in that folder, because that's when it has their fingerprints.

The full interface is in [#383](https://github.com/lucas42/lucos_media_metadata_api/issues/383).

## Consequences

### Positive

- Images set by other systems, or by hand, are kept.
- Matching uses the albums as they are now, including any that were renamed or merged by hand.
- Every request is safe to repeat. If one fails, only that image is affected, and the next weekly scan tries again.
- An interrupted scan does no harm, as nothing depends on having seen the whole library.

### Negative

- **Images can drift from the library.** If a cover or a track's embedded art is changed or deleted, the old image stays until someone clears it. The next scan then adds the current one, if there is one.
- **A wrong match also stays** until someone clears it.
- `lucos_media_metadata_manager` has no button for clearing an album's image, so for now that means using this API directly.
- Removing an image from `lucos_images` leaves broken links here, which have to be cleared by hand.
- There are about 255 more requests in each weekly scan. It already makes about 14,800.
- This API has matching logic that only one client uses today.

## Alternatives considered

- **One bulk request for the whole library**, which sets every matching album's image and clears the rest. This was the first design. It would remove old images automatically, but it would also wipe those set by other systems. It couldn't be sent after an incomplete scan, and one failure would stop every update that week.
- **A bulk request that only fills in missing images.** It would keep other systems' images, but then there's no need to send everything at once. It would also be about 5.5MB, and need fingerprints to be saved until the end of the scan.
- **One request per album, using its ID or name.** `lucos_media_import` doesn't know the IDs, and the names in the files miss any albums renamed or merged by hand.
- **Giving `lucos_media_import` read access.** It's the least work, but it's what lucas42 wants to avoid.
- **Using the track details that this API returns after each write.** It would work with write-only access, but it's still reading data to decide what to write.
- **Letting a track's embedded art replace its `img`.** The tag would always match the file, but it would undo changes made elsewhere.

## Amendment, 2026-12-29: albums also get images from their tracks

**Discussion:** [lucas42/lucos_media_import#252](https://github.com/lucas42/lucos_media_import/issues/252) and [#395](https://github.com/lucas42/lucos_media_metadata_api/issues/395)

In many albums, every track has the same embedded art, but there's no cover image in the folder, so the album has no image.

**Once a day, and at startup, this API gives each album without an image the one that more than half of its tracks share.** Tracks with no image count towards the total, and albums with only one track are included. Like `lucos_media_import`, it never replaces or removes an image. [#395](https://github.com/lucas42/lucos_media_metadata_api/issues/395) has the details, and is what will build it.

**Each image is only used for one album.** If several albums qualify for the same image, the one with the most tracks that have it gets it, and if there's a tie, none of them do. An image that any album already has isn't used for another.

That's because tracks from compilations often have the cover of a different release. After the first full music scan, 450 albums qualified for an image, but 58 of them shared one with another album that qualified. In most of those cases it looked like the wrong cover. With this rule, 413 albums get an image.

This API does it because it already holds all the data. `lucos_media_import` doesn't need to change, and it works on existing tracks without another scan.

### Consequences

- Every system that shows an album's image benefits, without changing.
- One track with missing or different art doesn't leave the whole album without an image.
- **Clearing an album's image doesn't last** if more than half of its tracks share one, because it's set again the next day. A wrong image has to be replaced with another.
- If the tracks' images change later, the album keeps the old one.
- Cover images in folders usually still win, as they're sent straight after the folder's tracks. One added later doesn't replace an image that came from the tracks.
- An album with one track may still get the wrong cover, such as that of a single. The rule about using an image once only catches this if another album has the same image.
- Two discs of the same album, or two records for it, can't both get the same image this way. Someone can still set it on both.

### Alternatives considered

- **Doing it whenever a track changes.** It would be immediate, but would often act before the whole album had been imported, and before the folder's cover image had been sent.
- **Doing it in `lucos_media_import`.** It would need another full scan, and would miss albums split across folders.
- **Working it out in `lucos_arachne` when an album is shown.** Nothing would be stored, so it couldn't go out of date, but every other system would have to do the same.
- **Using an image for every album that qualifies.** More albums would get the right image, such as second discs, but more would get a wrong one, and a wrong image stays until someone replaces it.
- **Only when every track matches.** One track with missing or different art would leave the album without an image.
