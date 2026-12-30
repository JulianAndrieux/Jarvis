//go:build integration

package assistant

import (
	"context"
	"os"
	"testing"
	"time"
)

func mongoStore(t *testing.T) *MongoStore {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI non défini, test ignoré")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := NewMongoStore(ctx, uri, "jarvis", "assistant_conversations_test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Même contrat que FakeStore, contre Atlas.
func TestMongoStore_Contract(t *testing.T) {
	storeContract(t, mongoStore(t), time.Now().Format("150405.000000"))
}

func TestMongoStore_Isolation(t *testing.T) {
	storeIsolationContract(t, mongoStore(t), time.Now().Format("150405.000000"))
}

func mongoScheduleStore(t *testing.T) *MongoScheduleStore {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI non défini, test ignoré")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := NewMongoScheduleStore(ctx, uri, "jarvis", "assistant_schedules_test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Même contrat que FakeScheduleStore, contre Atlas (instants tronqués à la
// seconde : Claim compare exactement).
func TestMongoScheduleStore_Contract(t *testing.T) {
	s := mongoScheduleStore(t)
	scheduleStoreContract(t, s, s.Directory(), time.Now().Format("150405.000000"))
}

func mongoSettingsStore(t *testing.T) *MongoSettingsStore {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI non défini, test ignoré")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := NewMongoSettingsStore(ctx, uri, "jarvis", "assistant_settings_test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Même contrat que FakeSettingsStore, contre Atlas.
func TestMongoSettingsStore_Contract(t *testing.T) {
	settingsContract(t, mongoSettingsStore(t), time.Now().Format("150405.000000"))
}

func TestMongoSettingsStore_Isolation(t *testing.T) {
	settingsIsolationContract(t, mongoSettingsStore(t), time.Now().Format("150405.000000"))
}

func mongoPreferenceStore(t *testing.T) *MongoPreferenceStore {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI non défini, test ignoré")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := NewMongoPreferenceStore(ctx, uri, "jarvis", "assistant_preferences_test")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Même contrat que FakePreferenceStore, contre Atlas.
func TestMongoPreferenceStore_Contract(t *testing.T) {
	preferenceContract(t, mongoPreferenceStore(t), time.Now().Format("150405.000000"))
}

func TestMongoPreferenceStore_Isolation(t *testing.T) {
	preferenceIsolationContract(t, mongoPreferenceStore(t), time.Now().Format("150405.000000"))
}

func TestMongoScheduleStore_Isolation(t *testing.T) {
	s := mongoScheduleStore(t)
	scheduleIsolationContract(t, s, s.Directory(), time.Now().Format("150405.000000"))
}
