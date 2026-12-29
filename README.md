# lucos_media_metadata_api
An API for managing media metadata.


## Dependencies

* docker
* docker compose

## Build-time Dependencies

* [Golang](https://golang.org/)
* github.com/mattn/go-sqlite3
* github.com/jmoiron/sqlx

## Running
`nice -19 docker compose up -d --no-build`

## Building
The build is configured to run in Dockerhub when a commit is pushed to the `main` branch in github.

## Running locally

* Install the build-time dependencies (see above)
* Run `go install`
* Run `lucos_media_metadata_api`

(The install command should add this to your $GOBIN.  Make sure you've added this to your $PATH correctly to find the command)

Accepts the following environment variables:

* *PORT* The tcp port to listen on.  Defaults to 8080

## Testing
Run `go test ./...`

[![CircleCI](https://circleci.com/gh/lucas42/lucos_media_metadata_api.svg?style=shield)](https://circleci.com/gh/lucas42/lucos_media_metadata_api)

For code coverage, run tests with:
`go test ./... -coverprofile=coverage.out`
Then, to view coverage report in browser, run:
`go tool cover -html=coverage.out`


## Images

This API stores image URLs; the images themselves are held elsewhere (normally lucos_images). Every URL must be `http` or `https`. All are published in RDF as `foaf:depiction`.

**Tracks** use the `img` tag, which holds one URL as both `name` and `uri` (send either or both):

```
PATCH /v3/tracks/{id}
{"tags": {"img": [{"name": "https://images.l42.eu/images/..."}]}}
```

Send `"img": []` to remove it. A change to `img` alone is sent to Loganne at level `detail`.

**Albums and artists** have an optional `image` field, accepted by `POST /v3/albums`, `PUT /v3/albums/{id}` and the `artists` equivalents. On `PUT`, leaving `image` out keeps it and `""` clears it. `name` is still required. When merging, the target keeps its image, or takes the first one from the sources.

**Setting an album's image from a list of its tracks.** `PUT /v3/albums/image` takes an image and the fingerprints of the tracks it goes with, so the client doesn't need to know about albums:

```
PUT /v3/albums/image
{"image": "https://images.l42.eu/images/...", "trackFingerprints": ["AQAB...", "AQAC..."]}
```

The image belongs to an album if more than half of the listed tracks are on that album, **and** more than half of the album's tracks are listed. Only fingerprints of tracks in this API count; others are ignored, and a repeat counts once. No other album is changed.

The album's image is replaced, unless the request has the header `If-None-Match: *`, which leaves alone an album which already has one. The response is the album, with an `Album-Action` header of `albumUpdated` if the image was set or replaced, or `noChange`. Only `albumUpdated` sends an event to Loganne, at level `detail`.

| Status | `code` | When |
|---|---|---|
| 400 | `bad_request` | The body can't be parsed, a field has the wrong type, or `trackFingerprints` is missing or empty |
| 400 | `invalid_image` | `image` isn't an `http` or `https` URL. This endpoint can't clear an image; `PUT /v3/albums/{id}` does that |
| 404 | `no_match` | No album meets both rules |

Wherever a track is returned, its `album` and `artist` tags include the `image` of each, if it has one. That field is read-only.

**Filling in album images from tracks.** Once a day (and at startup), each album with no image is given the one which more than half of its tracks share. An existing album image is never replaced or removed. Each image is only used for one album: if several qualify, the one with the most tracks that have it gets it (none of them do if there's a tie), and an image another album already has isn't used again.

This means clearing an album's image doesn't last if more than half of its tracks share one, because the job will set it again. To change it, set a different image instead.


## Backing Up
Copy the file from the docker host at /var/lib/docker/volumes/lucos_media_metadata_api_db/_data/media.sqlite
For example:
cp /var/lib/docker/volumes/lucos_media_metadata_api_db/_data/media.sqlite manual-backups/media-`date +%F`.sqlite