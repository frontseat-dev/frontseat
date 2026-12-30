// Adapted from Meta's dice/dice_tests/src/multiversion.rs under LICENSE-MIT.
use std::future::poll_fn;
use std::pin::Pin;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::task::Poll;

use allocative::Allocative;
use async_trait::async_trait;
use derive_more::Display;
use dice::{
    DetectCycles, Dice, DiceComputations, EqualityBehavior, Key, NoValueSerialize, ValueSerialize,
};
use dice_futures::cancellation::CancellationContext;
use pagable::{Pagable, PagableTypeTag};
use tokio::sync::Notify;

static CALLS: AtomicUsize = AtomicUsize::new(0);
static STARTED: Notify = Notify::const_new();
static RELEASE: Notify = Notify::const_new();
static STOPPED: Notify = Notify::const_new();

struct Worker;
impl Drop for Worker {
    fn drop(&mut self) {
        STOPPED.notify_one();
    }
}

#[derive(Allocative, Clone, Copy, Debug, Display, Eq, PartialEq, Hash, Pagable)]
struct Blocked;

impl PagableTypeTag for Blocked {
    fn pagable_type_tag_static() -> &'static str {
        "Blocked"
    }
}

#[async_trait]
impl Key for Blocked {
    type Value = u32;

    fn value_serialize() -> impl ValueSerialize<Value = Self::Value> {
        NoValueSerialize::<Self::Value>::new()
    }

    async fn compute(&self, _: &mut DiceComputations, _: &CancellationContext) -> Self::Value {
        if CALLS.fetch_add(1, Ordering::Relaxed) == 0 {
            let _worker = Worker;
            STARTED.notify_one();
            RELEASE.notified().await;
        }
        7
    }

    fn equality_behavior() -> EqualityBehavior<Self::Value> {
        EqualityBehavior::Compare(|x, y| x == y)
    }
}

// Poll the reader up to the point where it is waiting on the key.
async fn pending<F: Future>(mut reader: Pin<&mut F>) {
    poll_fn(|cx| {
        assert!(reader.as_mut().poll(cx).is_pending());
        Poll::Ready(())
    })
    .await;
}

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let dice = Dice::builder().build(DetectCycles::Enabled);
    let first = dice.updater().commit().await;
    let mut a = Box::pin(first.compute(&Blocked));
    pending(a.as_mut()).await;
    STARTED.notified().await;

    let second = dice.updater().commit().await;
    assert!(first.equivalent(&second));
    let mut b = Box::pin(second.compute(&Blocked));
    pending(b.as_mut()).await;
    drop(a);
    drop(first);

    let result = match std::env::args().nth(1).as_deref() {
        Some("survivor") => {
            RELEASE.notify_one();
            *b.await.unwrap()
        }
        Some("retry") => {
            drop(b);
            STOPPED.notified().await;
            *second.compute(&Blocked).await.unwrap()
        }
        _ => panic!("expected survivor or retry"),
    };
    let cached = *second.compute(&Blocked).await.unwrap();
    println!("{result} {cached} {}", CALLS.load(Ordering::Relaxed));
}
