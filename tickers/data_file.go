// Copyright (c) 2025 Visvasity LLC

package tickers

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"hash/crc64"
	"iter"
	"math"
	"os"
	"time"
)

// DataFile manages a binary file for storing ticker price with timestamp and
// crc checksum. Each price point is saved as <timestamp, price, checksum>
// tuple of 3 uint64 values in BigEndian format.
type DataFile struct {
	file          *os.File
	writer        *bufio.Writer
	offset        int64
	lastTimestamp uint64
}

// NewDataFile creates a new DataFile for the specified file, ensuring
// 24-byte alignment and initializing the last timestamp.
func NewDataFile(filename string) (*DataFile, error) {
	file, err := os.OpenFile(filename, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	offset := info.Size()
	// If file size is not 24-byte aligned, truncate to last complete record
	if offset%24 != 0 {
		newOffset := (offset / 24) * 24
		if err := file.Truncate(newOffset); err != nil {
			return nil, fmt.Errorf("failed to truncate file: %w", err)
		}
		offset = newOffset
	}
	// Find the last valid timestamp with CRC verification
	var lastTsNano uint64
	if offset > 0 {
		count := offset / 24
		for i := count - 1; i >= 0; i-- {
			ts, _, err := readPricePointAt(file, i)
			if err == nil {
				lastTsNano = uint64(ts.UTC().UnixNano())
				break
			}
		}
	}
	writer := bufio.NewWriter(file)
	return &DataFile{file: file, writer: writer, offset: offset, lastTimestamp: lastTsNano}, nil
}

// Close flushes the buffer and closes the file.
func (ds *DataFile) Close() error {
	if err := ds.writer.Flush(); err != nil {
		return err
	}
	return ds.file.Close()
}

// Size returns number of price points in the data store.
func (ds *DataFile) Size() int64 {
	return ds.offset / 24
}

// readPricePointAt reads the ticker price at the specified index with CRC verification
func readPricePointAt(file *os.File, index int64) (time.Time, float64, error) {
	if index < 0 {
		return time.Time{}, 0, fmt.Errorf("invalid index: %d", index)
	}
	offset := index * 24
	// Read 24 bytes (timestamp, value, crc)
	buf := make([]byte, 24)
	if _, err := file.ReadAt(buf, offset); err != nil {
		return time.Time{}, 0, fmt.Errorf("failed to read at offset %d: %w", offset, err)
	}
	// Extract timestamp
	tsNano := binary.BigEndian.Uint64(buf[0:8])
	// Extract value
	valueBits := binary.BigEndian.Uint64(buf[8:16])
	value := math.Float64frombits(valueBits)
	// Verify CRC64
	crcStored := binary.BigEndian.Uint64(buf[16:24])
	crcCalc := crc64.Checksum(buf[0:16], crc64.MakeTable(crc64.ISO))
	if crcStored != crcCalc {
		return time.Time{}, 0, fmt.Errorf("CRC verification failed at index %d", index)
	}
	return time.Unix(0, int64(tsNano)).UTC(), value, nil
}

// At reads the ticker price at the specified index. Returns a non-nil error if
// CRC checksum did not match the values.
func (ds *DataFile) At(index int64) (time.Time, float64, error) {
	return readPricePointAt(ds.file, index)
}

// Append adds a new ticker price to the file, ensuring the timestamp is in increasing order.
func (ds *DataFile) Append(value float64, timestamp time.Time) error {
	// Convert timestamp to uint64 (Unix nanoseconds)
	tsNano := uint64(timestamp.UTC().UnixNano())

	// Check if timestamp is in increasing order
	if tsNano <= ds.lastTimestamp {
		return fmt.Errorf("timestamp %v not greater than previous %v", timestamp, time.Unix(0, int64(ds.lastTimestamp)).UTC())
	}

	// Convert float64 to uint64 bits
	valueBits := math.Float64bits(value)

	// Calculate CRC64 for timestamp + value
	crcBuf := make([]byte, 16)
	binary.BigEndian.PutUint64(crcBuf[0:8], tsNano)
	binary.BigEndian.PutUint64(crcBuf[8:16], valueBits)
	crc := crc64.Checksum(crcBuf, crc64.MakeTable(crc64.ISO))

	// Check if buffer has enough space for 24 bytes
	if ds.writer.Available() < 24 {
		if err := ds.writer.Flush(); err != nil {
			return err
		}
	}

	// Write timestamp (8 bytes)
	if err := binary.Write(ds.writer, binary.BigEndian, tsNano); err != nil {
		return err
	}

	// Write value (8 bytes)
	if err := binary.Write(ds.writer, binary.BigEndian, valueBits); err != nil {
		return err
	}

	// Write CRC64 (8 bytes)
	if err := binary.Write(ds.writer, binary.BigEndian, crc); err != nil {
		return err
	}

	// Update offset and last timestamp
	ds.offset += 24
	ds.lastTimestamp = tsNano
	return nil
}

// All returns an iterator yielding (timestamp, value) pairs for all price
// points, skipping over the corrupted records.
func (ds *DataFile) All() iter.Seq2[time.Time, float64] {
	_ = ds.writer.Flush()
	return func(yield func(time.Time, float64) bool) {
		file, err := os.Open(ds.file.Name())
		if err != nil {
			return
		}
		defer file.Close()

		reader := bufio.NewReader(file)
		info, err := file.Stat()
		if err != nil {
			return
		}
		size := info.Size()
		offset := int64(0)

		for offset < size {
			buf := make([]byte, 24)
			_, err := reader.Read(buf)
			if err != nil {
				offset += 24
				continue
			}

			tsNano := binary.BigEndian.Uint64(buf[0:8])
			valueBits := binary.BigEndian.Uint64(buf[8:16])
			value := math.Float64frombits(valueBits)
			crcStored := binary.BigEndian.Uint64(buf[16:24])
			crcCalc := crc64.Checksum(buf[0:16], crc64.MakeTable(crc64.ISO))
			offset += 24

			if crcStored != crcCalc {
				continue
			}

			if !yield(time.Unix(0, int64(tsNano)).UTC(), value) {
				return
			}
		}
	}
}

// PriceAt finds the price at the given timestamp or the closest timestamp
// after it using binary search, ignoring records that fail CRC verification.
// Returns the timestamp, price, and an error if no valid record is found.
func (ds *DataFile) PriceAt(target time.Time) (time.Time, float64, error) {
	count := ds.Size()
	if count == 0 {
		return time.Time{}, 0, fmt.Errorf("no records in file")
	}

	targetNano := uint64(target.UTC().UnixNano())
	low, high := int64(0), count-1
	closestAfter := int64(-1)

	for low <= high {
		mid := (low + high) / 2
		ts, value, err := ds.At(mid)
		if err != nil {
			// Skip invalid record (e.g., CRC failure) and narrow search
			if mid == low {
				low = mid + 1
			} else {
				high = mid - 1
			}
			continue
		}
		tsNano := uint64(ts.UTC().UnixNano())

		if tsNano == targetNano {
			return ts, value, nil
		}
		if tsNano < targetNano {
			low = mid + 1
		} else {
			closestAfter = mid
			high = mid - 1
		}
	}

	if closestAfter == -1 || closestAfter >= count {
		// Search forward from low to find the first valid record after target
		for i := low; i < count; i++ {
			ts, value, err := ds.At(i)
			if err == nil {
				return ts, value, nil
			}
		}
		return time.Time{}, 0, fmt.Errorf("no valid record found after timestamp %v", target)
	}

	// Get the record at closestAfter, or search forward for the next valid one
	for i := closestAfter; i < count; i++ {
		ts, value, err := ds.At(i)
		if err == nil {
			return ts, value, nil
		}
	}

	return time.Time{}, 0, fmt.Errorf("no valid record found after timestamp %v", target)
}
