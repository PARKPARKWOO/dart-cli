package broker

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

const protocolOverheadLimit = int64(8 << 10)

var errLineTooLarge = errors.New("JSONL record too large")

func readLine(reader *bufio.Reader, limit int64) ([]byte, error) {
	var out []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if int64(len(out))+int64(len(fragment)) > limit+1 {
			return nil, errLineTooLarge
		}
		out = append(out, fragment...)
		switch {
		case err == nil:
			out = bytes.TrimSuffix(out, []byte("\n"))
			out = bytes.TrimSuffix(out, []byte("\r"))
			return out, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return out, err
		}
	}
}

func writeAll(w io.Writer, raw []byte) error {
	written, err := io.Copy(w, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if written != int64(len(raw)) {
		return io.ErrShortWrite
	}
	return nil
}
