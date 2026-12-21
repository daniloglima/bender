package bender_test

import (
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
)

func BenchmarkParallelSingletonResolution(b *testing.B) {
	c := bender.New(bender.ModuleFunc(func(binder *bender.Binder) {
		bender.Provide[*Database](binder).In(bender.SingletonScope()).Register(func() *Database {
			return &Database{ConnectionString: "postgres://parallel"}
		})
	}))
	_ = bender.MustResolve[*Database](c)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = bender.Resolve[*Database](c)
		}
	})
}

func BenchmarkGraphCompilation(b *testing.B) {
	mod := bender.ModuleFunc(func(binder *bender.Binder) {
		bender.Provide[*Database](binder).In(bender.SingletonScope()).Register(func() *Database {
			return &Database{}
		})
		bender.Provide[*UserRepository](binder).In(bender.SingletonScope()).Register(NewUserRepository)
		bender.Provide[*UserService](binder).Register(NewUserService)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := bender.New(mod)
		_ = c.Validate()
	}
}

func BenchmarkMultipleRuntimesParallel(b *testing.B) {
	mod := bender.ModuleFunc(func(binder *bender.Binder) {
		bender.Provide[*Database](binder).In(bender.SingletonScope()).Register(func() *Database {
			return &Database{}
		})
	})

	c1 := bender.New(mod)
	c2 := bender.New(mod)
	var toggle atomic.Uint64

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if toggle.Add(1)&1 == 0 {
				_, _ = bender.Resolve[*Database](c1)
			} else {
				_, _ = bender.Resolve[*Database](c2)
			}
		}
	})
}

func BenchmarkContainerShutdown(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		c := bender.New(bender.ModuleFunc(func(binder *bender.Binder) {
			bender.Provide[bender.Disposable](binder).In(bender.SingletonScope()).Register(func() bender.Disposable {
				return bender.DisposableFunc(func() error { return nil })
			})
		}))
		_, _ = bender.Resolve[bender.Disposable](c)
		_ = c.Dispose()
	}
}
