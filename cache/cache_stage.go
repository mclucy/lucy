package cache

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/mclucy/lucy/cas"
)

// stage retains a downloaded response until verification. It writes to the
// network cache when it is usable and otherwise to a private temporary store,
// so a response still reaches its destination with caching disabled.
type stage struct {
	client *Client
	writer *cas.Writer
	store  *cas.Store
	dir    string
	cached bool
}

func (c *Client) newStage() (*stage, error) {
	writer, err := c.cache().newWriter()
	if err == nil {
		return &stage{client: c, writer: writer, cached: true}, nil
	}
	if !errors.Is(err, ErrDisabled) {
		c.logger.Warn(fmt.Errorf("cache staging unavailable: %w", err))
	}
	s := &stage{client: c}
	if err := s.openTemporary(nil); err != nil {
		return nil, err
	}
	return s, nil
}

// openTemporary creates a temporary store that continues a written prefix.
func (s *stage) openTemporary(prefix *cas.Writer) (resultErr error) {
	directory, err := os.MkdirTemp("", "lucy-download-")
	if err != nil {
		return err
	}
	store, err := cas.New(directory)
	if err != nil {
		return errors.Join(err, os.RemoveAll(directory))
	}
	var writer *cas.Writer
	if prefix == nil {
		writer, err = store.NewWriter()
	} else {
		writer, err = prefix.MoveTo(store)
	}
	if err != nil {
		return errors.Join(err, store.Close(), os.RemoveAll(directory))
	}
	s.store, s.dir, s.writer = store, directory, writer
	return nil
}

// degrade moves a cached stage to its temporary fallback, preserving the
// written prefix, so a cache write failure after the download started does not
// lose the response.
func (s *stage) degrade() error {
	if !s.cached {
		return errors.New("cache stage cannot degrade")
	}
	writer := s.writer
	if err := s.openTemporary(writer); err != nil {
		return err
	}
	s.cached = false
	if err := writer.Abort(); err != nil {
		s.client.logger.Debug(fmt.Errorf("could not remove the failed cache stage: %w", err))
	}
	return nil
}

func (s *stage) Write(data []byte) (int, error) {
	count, err := s.writer.Write(data)
	if err == nil {
		return count, nil
	}
	if !s.cached {
		return count, err
	}
	s.client.logger.Warn(fmt.Errorf("cache stage write failed, retaining response: %w", err))
	if err := s.degrade(); err != nil {
		return count, err
	}
	rest, err := s.Write(data[count:])
	return count + rest, err
}

func (s *stage) Seal() (cas.Object, error) {
	object, err := s.writer.Seal(nil)
	if err == nil {
		return object, nil
	}
	if !s.cached {
		return cas.Object{}, err
	}
	s.client.logger.Warn(fmt.Errorf("cache stage sync failed, retaining response: %w", err))
	if err := s.degrade(); err != nil {
		return cas.Object{}, err
	}
	return s.Seal()
}

func (s *stage) Rewind() error {
	return s.writer.Rewind()
}

func (s *stage) Reader() io.Reader {
	return s.writer
}

func (s *stage) cacheable() bool {
	return s.cached
}

func (s *stage) Close() error {
	err := s.writer.Abort()
	if s.store != nil {
		err = errors.Join(err, s.store.Close(), os.RemoveAll(s.dir))
	}
	return err
}
