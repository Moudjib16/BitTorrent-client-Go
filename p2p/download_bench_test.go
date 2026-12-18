package p2p

import (
	"context"
	"crypto/sha1"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

type discardWriterAt struct{}

func (discardWriterAt) WriteAt(p []byte, _ int64) (int, error) {
	return len(p), nil
}

func startBenchPeer(b *testing.B, infoHash [20]byte, data []byte, pieceLen int64) (Peer, func()) {
	b.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		req := make([]byte, handshakeLen)
		if _, err := io.ReadFull(conn, req); err != nil {
			return
		}

		resp := make([]byte, handshakeLen)
		resp[0] = byte(len(protocolName))
		copy(resp[1:20], protocolName)
		copy(resp[28:48], infoHash[:])
		if _, err := conn.Write(resp); err != nil {
			return
		}

		pieceCount := int((int64(len(data)) + pieceLen - 1) / pieceLen)
		has := newBitfield(pieceCount)
		for i := 0; i < pieceCount; i++ {
			has.setPiece(i)
		}
		if err := writeMessage(conn, msgBitfield, has); err != nil {
			return
		}
		if err := writeMessage(conn, msgUnchoke, nil); err != nil {
			return
		}

		payload := make([]byte, 8+blockSize)
		for {
			msg, err := readMessage(conn)
			if err != nil {
				return
			}
			if msg == nil || msg.ID != msgRequest {
				continue
			}

			index := binary.BigEndian.Uint32(msg.Payload[0:4])
			begin := binary.BigEndian.Uint32(msg.Payload[4:8])
			length := binary.BigEndian.Uint32(msg.Payload[8:12])
			start := int64(index)*pieceLen + int64(begin)
			block := data[start : start+int64(length)]

			binary.BigEndian.PutUint32(payload[0:4], index)
			binary.BigEndian.PutUint32(payload[4:8], begin)
			copy(payload[8:], block)
			if err := writeMessage(conn, msgPiece, payload[:8+len(block)]); err != nil {
				return
			}
		}
	}()

	addr := ln.Addr().(*net.TCPAddr)
	return Peer{IP: addr.IP, Port: uint16(addr.Port)}, func() {
		ln.Close()
		<-done
	}
}

func BenchmarkDownload(b *testing.B) {
	const (
		totalSize = 4 << 20   // 4 MiB
		pieceLen  = 256 << 10 // 256 KiB
	)

	data := make([]byte, totalSize)
	for i := range data {
		data[i] = byte(i * 31)
	}

	var hashes [][20]byte
	for offset := int64(0); offset < totalSize; offset += pieceLen {
		end := offset + pieceLen
		if end > totalSize {
			end = totalSize
		}
		hashes = append(hashes, sha1.Sum(data[offset:end]))
	}
	infoHash := [20]byte{9, 8, 7, 6}

	for _, tc := range []struct {
		name  string
		peers int
	}{
		{name: "1peer", peers: 1},
		{name: "4peers", peers: 4},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(totalSize)

			for i := 0; i < b.N; i++ {
				b.StopTimer()
				peers := make([]Peer, tc.peers)
				closers := make([]func(), tc.peers)
				for j := 0; j < tc.peers; j++ {
					peers[j], closers[j] = startBenchPeer(b, infoHash, data, pieceLen)
				}
				torrent := Torrent{
					Peers:       peers,
					InfoHash:    infoHash,
					PieceHashes: hashes,
					PieceLength: pieceLen,
					Length:      totalSize,
				}
				b.StartTimer()

				if err := torrent.Download(context.Background(), discardWriterAt{}, nil); err != nil {
					b.Fatal(err)
				}

				b.StopTimer()
				for _, closePeer := range closers {
					closePeer()
				}
				b.StartTimer()
			}
		})
	}
}
