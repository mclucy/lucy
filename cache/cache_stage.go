package cache

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"os"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/log"
)

// stageState is where a response is retained before verification. Exactly one
// variant is active.
//
//sumtype:decl
type stageState interface{ isStageState() }

type cachedState struct {
	writer   *cas.Writer
	fallback stageFallback
}

type temporaryState struct {
	writer *cas.Writer
	store  *cas.Store
	dir    string
}

type memoryState struct{ hasher hash.Hash }

func (*cachedState) isStageState()    {}
func (*temporaryState) isStageState() {}
func (*memoryState) isStageState()    {}

// stageFallback is where a stage continues when cache storage fails.
//
//sumtype:decl
type stageFallback interface{ isStageFallback() }

type (
	fallbackDisk   struct{}
	fallbackMemory struct{}
)

func (fallbackDisk) isStageFallback()   {}
func (fallbackMemory) isStageFallback() {}

// stage retains a response until verification. It writes to the network cache
// and degrades to disk or memory when cache storage cannot accept the stream.
type stage struct {
	state  stageState
	logger *log.Logger
}

func (c *Client) newDownloadStage() (*stage, error) {
	stage := &stage{logger: c.logger}
	writer, err := c.cache().newWriter()
	if err == nil {
		stage.state = &cachedState{writer: writer, fallback: fallbackDisk{}}
		return stage, nil
	}
	if !errors.Is(err, ErrDisabled) {
		c.logger.Warn(fmt.Errorf("cache staging unavailable: %w", err))
	}
	state, err := stage.diskState(nil)
	if err != nil {
		return nil, err
	}
	stage.state = state
	return stage, nil
}

func (c *Client) newByteStage() *stage {
	stage := &stage{logger: c.logger}
	writer, err := c.cache().newWriter()
	if err == nil {
		stage.state = &cachedState{writer: writer, fallback: fallbackMemory{}}
		return stage
	}
	if !errors.Is(err, ErrDisabled) {
		c.logger.Warn(fmt.Errorf("cache staging unavailable: %w", err))
	}
	stage.state = &memoryState{hasher: sha256.New()}
	return stage
}

// diskState creates a temporary store that continues a written prefix.
func (s *stage) diskState(writer *cas.Writer) (*temporaryState, error) {
	directory, err := os.MkdirTemp("", "lucy-download-")
	if err != nil {
		return nil, err
	}
	store, err := cas.New(directory)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(directory))
	}
	var replacement *cas.Writer
	if writer == nil {
		replacement, err = store.NewWriter()
	} else {
		replacement, err = writer.MoveTo(store)
	}
	if err != nil {
		return nil, errors.Join(err, store.Close(), os.RemoveAll(directory))
	}
	return &temporaryState{writer: replacement, store: store, dir: directory}, nil
}

// degrade moves a cached stage to its fallback, preserving the written prefix.
func (s *stage) degrade() error {
	state, ok := s.state.(*cachedState)
	if !ok {
		return fmt.Errorf("cache stage cannot degrade")
	}
	switch state.fallback.(type) {
	case fallbackDisk:
		replacement, err := s.diskState(state.writer)
		if err != nil {
			return err
		}
		if err := state.writer.Abort(); err != nil {
			s.logger.Debug(fmt.Errorf("could not remove the failed cache stage: %w", err))
		}
		s.state = replacement
	case fallbackMemory:
		hasher, err := state.writer.DetachHash()
		if err != nil {
			return err
		}
		if err := state.writer.Abort(); err != nil {
			s.logger.Debug(fmt.Errorf("could not remove the failed cache stage: %w", err))
		}
		s.state = &memoryState{hasher: hasher}
	}
	return nil
}

func (s *stage) Write(data []byte) (int, error) {
	switch state := s.state.(type) {
	case *cachedState:
		count, err := state.writer.Write(data)
		if err == nil {
			return count, nil
		}
		s.logger.Warn(fmt.Errorf("cache stage write failed, retaining response: %w", err))
		if err := s.degrade(); err != nil {
			return count, err
		}
		rest, err := s.Write(data[count:])
		return count + rest, err
	case *temporaryState:
		return state.writer.Write(data)
	case *memoryState:
		return state.hasher.Write(data)
	}
	return 0, fmt.Errorf("cache stage has no state")
}

func (s *stage) Seal() (cas.Object, error) {
	switch state := s.state.(type) {
	case *cachedState:
		object, err := state.writer.Seal(nil)
		if err == nil {
			return object, nil
		}
		s.logger.Warn(fmt.Errorf("cache stage sync failed, retaining response: %w", err))
		if err := s.degrade(); err != nil {
			return cas.Object{}, err
		}
		return s.Seal()
	case *temporaryState:
		return state.writer.Seal(nil)
	case *memoryState:
		var digest cas.Digest
		state.hasher.Sum(digest[:0])
		return cas.Object{Digest: digest}, nil
	}
	return cas.Object{}, fmt.Errorf("cache stage has no state")
}

func (s *stage) Rewind() error {
	switch state := s.state.(type) {
	case *cachedState:
		return state.writer.Rewind()
	case *temporaryState:
		return state.writer.Rewind()
	case *memoryState:
		return fmt.Errorf("memory cache stage cannot rewind")
	}
	return fmt.Errorf("cache stage has no state")
}

func (s *stage) Writer() *cas.Writer {
	switch state := s.state.(type) {
	case *cachedState:
		return state.writer
	case *temporaryState:
		return state.writer
	case *memoryState:
		return nil
	}
	return nil
}

func (s *stage) cacheable() bool {
	_, ok := s.state.(*cachedState)
	return ok
}

func (s *stage) Close() error {
	switch state := s.state.(type) {
	case *cachedState:
		return state.writer.Abort()
	case *temporaryState:
		return errors.Join(
			state.writer.Abort(),
			state.store.Close(),
			os.RemoveAll(state.dir),
		)
	case *memoryState:
		return nil
	}
	return nil
}
