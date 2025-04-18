// Copyright (c) 2025 Visvasity LLC

package tickers

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestDataFile verifies that all DataFile methods work as expected.
func TestDataFile(t *testing.T) {
	// Create a temporary file for testing
	filename := filepath.Join(t.TempDir(), "test_prices.bin")
	defer os.Remove(filename)

	// Test NewDataFile
	store, err := NewDataFile(filename)
	if err != nil {
		t.Fatalf("NewDataFile failed: %v", err)
	}
	defer store.Close()

	// Verify initial state
	if count := store.Size(); count != 0 {
		t.Errorf("Expected count 0, got %d", count)
	}
	if store.lastTimestamp != 0 {
		t.Errorf("Expected lastTimestamp 0, got %d", store.lastTimestamp)
	}
	if store.offset != 0 {
		t.Errorf("Expected offset 0, got %d", store.offset)
	}

	// Test AppendData
	baseTime := time.Now().UTC()
	pricePoints := []struct {
		value float64
		ts    time.Time
	}{
		{23.5, baseTime},
		{45.7, baseTime.Add(time.Hour)},
		{12.3, baseTime.Add(2 * time.Hour)},
	}

	for i, pp := range pricePoints {
		err := store.Append(pp.value, pp.ts)
		if err != nil {
			t.Errorf("AppendData #%d failed: %v", i, err)
		}
	}

	// Test Count
	if count := store.Size(); count != 3 {
		t.Errorf("Expected count 3, got %d", count)
	}

	// Test Iter
	iterCount := 0
	for ts, val := range store.All() {
		expected := pricePoints[iterCount]
		if !ts.Equal(expected.ts) {
			t.Errorf("Iter #%d: expected timestamp %v, got %v", iterCount, expected.ts, ts)
		}
		if val != expected.value {
			t.Errorf("Iter #%d: expected value %f, got %f", iterCount, expected.value, val)
		}
		iterCount++
	}
	if iterCount != 3 {
		t.Errorf("Expected 3 iterations, got %d", iterCount)
	}

	// Test price point using At.
	for i, pp := range pricePoints {
		ts, value, err := store.At(int64(i))
		if err != nil {
			t.Errorf("At #%d failed: %v", i, err)
		}
		if !ts.Equal(pp.ts) {
			t.Errorf("At #%d: expected timestamp %v, got %v", i, pp.ts, ts)
		}
		if value != pp.value {
			t.Errorf("At #%d: expected value %f, got %f", i, pp.value, value)
		}
	}

	// Test At with invalid index
	_, _, err = store.At(3)
	if err == nil {
		t.Error("At with invalid index should fail")
	}

	// Test PriceAt (exact match)
	for i, pp := range pricePoints {
		ts, value, err := store.PriceAt(pp.ts)
		if err != nil {
			t.Errorf("PriceAt #%d failed: %v", i, err)
		}
		if !ts.Equal(pp.ts) {
			t.Errorf("PriceAt #%d: expected timestamp %v, got %v", i, pp.ts, ts)
		}
		if value != pp.value {
			t.Errorf("PriceAt #%d: expected value %f, got %f", i, pp.value, value)
		}
	}

	// Test PriceAt (closest after)
	target := baseTime.Add(30 * time.Minute)
	ts, value, err := store.PriceAt(target)
	if err != nil {
		t.Errorf("PriceAt closest after failed: %v", err)
	}
	expectedTs := baseTime.Add(time.Hour)
	if !ts.Equal(expectedTs) {
		t.Errorf("PriceAt closest after: expected timestamp %v, got %v", expectedTs, ts)
	}
	if value != 45.7 {
		t.Errorf("PriceAt closest after: expected value %f, got %f", 45.7, value)
	}

	// Test AppendData with non-increasing timestamp
	err = store.Append(50.0, baseTime)
	if err == nil {
		t.Error("AppendData with non-increasing timestamp should fail")
	}

	// Test corrupted record handling
	file, err := os.OpenFile(filename, os.O_RDWR, 0644)
	if err != nil {
		t.Fatalf("Failed to open file for corruption: %v", err)
	}
	defer file.Close()

	// Corrupt the second record's CRC (offset 24, bytes 40-48)
	invalidCRC := make([]byte, 8)
	binary.BigEndian.PutUint64(invalidCRC, 0)
	_, err = file.WriteAt(invalidCRC, 40)
	if err != nil {
		t.Fatalf("Failed to corrupt record: %v", err)
	}

	// Reopen DataFile
	store, err = NewDataFile(filename)
	if err != nil {
		t.Fatalf("NewDataFile after corruption failed: %v", err)
	}
	defer store.Close()

	// Verify Iter skips corrupted record
	iterCount = 0
	for ts, val := range store.All() {
		expected := pricePoints[iterCount]
		if iterCount == 1 {
			expected = pricePoints[2] // Skip corrupted second record
		}
		if !ts.Equal(expected.ts) {
			t.Errorf("Iter after corruption #%d: expected timestamp %v, got %v", iterCount, expected.ts, ts)
		}
		if val != expected.value {
			t.Errorf("Iter after corruption #%d: expected value %f, got %f", iterCount, expected.value, val)
		}
		iterCount++
	}
	if iterCount != 2 {
		t.Errorf("Expected 2 valid iterations after corruption, got %d", iterCount)
	}

	// Verify PriceAt skips corrupted record
	ts, value, err = store.PriceAt(baseTime.Add(30 * time.Minute))
	if err != nil {
		t.Errorf("PriceAt after corruption failed: %v", err)
	}
	if !ts.Equal(baseTime.Add(2 * time.Hour)) {
		t.Errorf("PriceAt after corruption: expected timestamp %v, got %v", baseTime.Add(2*time.Hour), ts)
	}
	if value != 12.3 {
		t.Errorf("PriceAt after corruption: expected value %f, got %f", 12.3, value)
	}

	// Test Close
	if err := store.Close(); err != nil {
		t.Errorf("Close failed: %v", err)
	}
}
