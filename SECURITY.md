# Security

This is a small learning project that talks to untrusted `.torrent` files,
trackers and peers. Every network and file input is treated as potentially
malformed or hostile.

If you find a bug with security impact, please open a GitHub issue (or a
private security advisory on the repository if you prefer not to post it
publicly).

## Threat model

| Threat | What the client does | Where |
| --- | --- | --- |
| Path traversal in multi-file `.torrent` | Splits each path part on `/` and `\`, rejects `.`, `..`, absolute paths, drive letters and empty paths, then re-checks with `filepath.Rel` that the joined path stays inside the target folder. | `torrentfile/paths.go` |
| Oversized tracker response | Restricts announce URLs to `http`/`https` and wraps the body in `io.LimitReader(..., 4<<20)` (4 MiB) before bencode decoding. Skips invalid IPs and port `0` entries. | `tracker/tracker.go` |
| Oversized peer wire message | Rejects any message whose length prefix exceeds 16 MiB (`maxMessageSize`) before allocating the read buffer. | `p2p/message.go` |
| Wrong swarm / spoofed peer | Drops the connection if the handshake does not match `"BitTorrent protocol"` or echoes a different `info_hash`. | `p2p/handshake.go` |
| Corrupt or mismatched piece data | Checks incoming block index and bounds (`begin + len <= piece length`), verifies SHA-1 over the full piece before writing to disk, releases the piece back to the queue on mismatch, and disconnects the peer. | `p2p/download.go` |
| Hung tracker or peer | Bounds every network step: tracker request 15s, TCP dial 10s, handshake 15s, idle/choked read 30s, block write 60s, block read 60s. Cancelling the shared context closes all active sockets. | `tracker/tracker.go`, `p2p/download.go` |
| Length / metadata mismatch | Rejects torrents with non-positive piece length, empty data, malformed `pieces` byte length, or piece hash counts that do not match the total length. | `torrentfile/torrentfile.go`, `p2p/pieces.go` |

## Known gaps

A few things are not hardened yet:

- `info.name` is passed directly to `filepath.Join(dir, t.Name)` in
  `DownloadToDir` rather than going through `cleanPath`.
- Output file creation does not check for pre-existing symlinks inside the
  download directory.
- Peer traffic is plaintext (no protocol encryption), and the tracker response
  is accepted without capping how many peers are spawned if a tracker ignores
  `numwant=50`.
- There is no checksum verification of existing files on disk because resume
  is not implemented.
