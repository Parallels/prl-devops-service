package telemetry

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBucketPow2GB(t *testing.T) {
	assert.Equal(t, 1, bucketPow2GB(0))
	assert.Equal(t, 8, bucketPow2GB(7.9))
	assert.Equal(t, 8, bucketPow2GB(8))
	assert.Equal(t, 16, bucketPow2GB(15.6))
	assert.Equal(t, 32, bucketPow2GB(24))
	assert.Equal(t, 512, bucketPow2GB(460))
}

func TestBucketPercent(t *testing.T) {
	assert.Equal(t, 0, bucketPercent(-5))
	assert.Equal(t, 40, bucketPercent(47.9))
	assert.Equal(t, 100, bucketPercent(100))
	assert.Equal(t, 100, bucketPercent(140))
}

func TestGuestOsPattern(t *testing.T) {
	assert.True(t, guestOsPattern.MatchString("win-11"))
	assert.True(t, guestOsPattern.MatchString("ubuntu"))
	assert.False(t, guestOsPattern.MatchString("Alice's Windows Machine"))
	assert.False(t, guestOsPattern.MatchString("a-very-long-custom-os-name-here"))
}
