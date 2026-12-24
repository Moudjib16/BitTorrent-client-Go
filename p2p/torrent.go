package p2p

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// progressInterval is how often the status of a download is reported.
	progressInterval = time.Second
	// maxPeers caps how many peer workers are spawned even if a tracker
	// ignores numwant and returns a huge list.
	maxPeers = 50
)

// Torrent is everything needed to download one torrent.
type Torrent struct {
	Peers       []Peer
	PeerID      [20]byte
	InfoHash    [20]byte
	PieceHashes [][20]byte
	PieceLength int64
	Length      int64
	Name        string
}

// Download fetches every piece and writes it to out. The writer must be safe
// to use from multiple goroutines, since each peer writes its own pieces.
//
// If progress is not nil it is called about once a second with the state of
// the download, and once more when everything is done.
func (t *Torrent) Download(ctx context.Context, out io.WriterAt, progress func(Progress)) error {
	if len(t.Peers) == 0 {
		return fmt.Errorf("no peers to download from")
	}

	pm, err := newPieceManager(t.PieceLength, t.Length, t.PieceHashes)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var connMu sync.Mutex
	var conns []net.Conn
	closeConns := func() {
		connMu.Lock()
		defer connMu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	}
	go func() {
		<-ctx.Done()
		closeConns()
	}()

	// addConn returns false if the download is already finished.
	addConn := func(c net.Conn) bool {
		connMu.Lock()
		defer connMu.Unlock()
		if ctx.Err() != nil {
			return false
		}
		conns = append(conns, c)
		return true
	}

	peers := t.Peers
	if len(peers) > maxPeers {
		peers = peers[:maxPeers]
	}

	var connected atomic.Int64
	report := func() {
		if progress == nil {
			return
		}
		progress(pm.progress(int(connected.Load()), len(peers)))
	}

	stopReporting := make(chan struct{})
	var reportWG sync.WaitGroup
	if progress != nil {
		report()
		reportWG.Add(1)
		go func() {
			defer reportWG.Done()
			ticker := time.NewTicker(progressInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					report()
				case <-stopReporting:
					return
				}
			}
		}()
	}

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error

	for _, peer := range peers {
		wg.Add(1)
		go func(p Peer) {
			defer wg.Done()

			err := t.downloadFromPeer(ctx, p, pm, out, addConn, &connected)
			if pm.isDone() {
				cancel()
				return
			}
			if err != nil && ctx.Err() == nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}(peer)
	}
	wg.Wait()
	close(stopReporting)
	reportWG.Wait()
	report()

	if !pm.isDone() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		errMu.Lock()
		defer errMu.Unlock()
		if firstErr != nil {
			return fmt.Errorf("download incomplete (%d of %d pieces): %w", pm.doneCount(), pm.total(), firstErr)
		}
		return fmt.Errorf("download incomplete (%d of %d pieces)", pm.doneCount(), pm.total())
	}
	return nil
}
