//go:build integration

package webapp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// newTestMongoFolderStore : la collection folders_test de la base de
// test, vidée de ce test à la fin (filtre sur les environnements du
// tampon).
func newTestMongoFolderStore(t *testing.T, stamp string) *MongoFolderStore {
	t.Helper()
	jobs := newTestMongoStore(t)
	fs := NewMongoFolderStore(jobs.Database(), "folders_test")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := fs.EnsureIndexes(ctx); err != nil {
		t.Fatalf("EnsureIndexes : %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := fs.Collection.DeleteMany(ctx, bson.M{"env_id": bson.M{"$regex": stamp + "$"}}); err != nil {
			t.Logf("cleanup folders: %v", err)
		}
	})
	return fs
}

func TestMongoFolderStore_Contract(t *testing.T) {
	stamp := fmt.Sprintf("fc%d", time.Now().UnixNano())
	folderStoreContract(t, newTestMongoFolderStore(t, stamp), stamp)
}

func TestMongoFolderStore_IsolationContract(t *testing.T) {
	stamp := fmt.Sprintf("fi%d", time.Now().UnixNano())
	folderIsolationContract(t, newTestMongoFolderStore(t, stamp), stamp)
}

// Deux créations simultanées du même nom au même endroit : l'index unique
// en laisse passer une seule.
func TestMongoFolderStore_UniqueIndexRejectsConcurrentDuplicates(t *testing.T) {
	stamp := fmt.Sprintf("fu%d", time.Now().UnixNano())
	s := newTestMongoFolderStore(t, stamp).For(envScope(tenancy.EnvID("U-" + stamp)))
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.CreateFolder(context.Background(), Folder{ID: fmt.Sprintf("u%d-%s", i, stamp), Name: "Factures", CreatedAt: time.Now()})
		}(i)
	}
	wg.Wait()
	ok, exists := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrFolderExists):
			exists++
		default:
			t.Errorf("erreur inattendue : %v", err)
		}
	}
	if ok != 1 || exists != 1 {
		t.Errorf("réussites=%d, ErrFolderExists=%d : veut 1 et 1", ok, exists)
	}
}
