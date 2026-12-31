// Adapted from Meta's dice/dice_tests/src/multiversion.rs under LICENSE-MIT.
mod leaf;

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
enum Probe {
    Blocked,
    Early,
    Late,
}

use Probe::Blocked;

impl PagableTypeTag for Probe {
    fn pagable_type_tag_static() -> &'static str {
        "Probe"
    }
}

#[async_trait]
impl Key for Probe {
    type Value = u32;

    fn value_serialize() -> impl ValueSerialize<Value = Self::Value> {
        NoValueSerialize::<Self::Value>::new()
    }

    async fn compute(&self, ctx: &mut DiceComputations, _: &CancellationContext) -> Self::Value {
        if !matches!(self, Blocked) {
            CALLS.fetch_add(1, Ordering::Relaxed);
            return *ctx.compute(&leaf::Leaf(0)).await.unwrap();
        }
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
    let scenario = std::env::args().nth(1).unwrap();
    if matches!(
        scenario.as_str(),
        "restore" | "unread" | "adjacent" | "successive" | "inherited"
    ) {
        let supply = |id, value| {
            let mut u = dice.updater();
            u.changed_to([(leaf::Leaf(id), value)]).unwrap();
            u
        };
        let first = supply(0, 7).commit().await;
        if scenario == "inherited" {
            let survivor = supply(8, 1).commit().await;
            let parent = supply(8, 2).commit().await;
            let original = *first.compute(&Probe::Late).await.unwrap();
            drop(first);
            let child = supply(8, 3).commit().await;
            drop(parent);
            let inherited = *child.compute(&Probe::Late).await.unwrap();
            drop(child);
            let shared = *survivor.compute(&Probe::Late).await.unwrap();
            println!(
                "{original} {inherited} {shared} {}",
                CALLS.load(Ordering::Relaxed)
            );
            return;
        }
        if scenario == "adjacent" || scenario == "successive" {
            let middle = supply(8, 8).commit().await;
            assert!(!first.equivalent(&middle));
            let next = if scenario == "successive" {
                let next = supply(8, 9).commit().await;
                assert!(!middle.equivalent(&next));
                Some(next)
            } else {
                None
            };
            let latest = supply(0, 8).commit().await;
            let original = *first.compute(&Probe::Late).await.unwrap();
            drop(first);
            let reader = if let Some(next) = next {
                assert_eq!(*middle.compute(&Probe::Late).await.unwrap(), 7);
                drop(middle);
                next
            } else {
                middle
            };
            let shared = *reader.compute(&Probe::Late).await.unwrap();
            let changed = *latest.compute(&Probe::Late).await.unwrap();
            println!(
                "{original} {shared} {changed} {}",
                CALLS.load(Ordering::Relaxed)
            );
            return;
        }
        if scenario == "restore" {
            assert_eq!(*first.compute(&Probe::Early).await.unwrap(), 7);
        }
        let middle = supply(0, 8).commit().await;
        let latest = supply(0, 7).commit().await;
        let original = *first.compute(&Probe::Late).await.unwrap();
        drop(first);
        let restored = *latest.compute(&Probe::Late).await.unwrap();
        let changed = *middle.compute(&Probe::Late).await.unwrap();
        println!(
            "{original} {restored} {changed} {}",
            CALLS.load(Ordering::Relaxed)
        );
        return;
    }
    let first = dice.updater().commit().await;
    if matches!(scenario.as_str(), "older" | "newer" | "forced") {
        let mut update = dice.updater();
        if scenario == "forced" {
            update.changed([Blocked]).unwrap();
        } else {
            update.changed_to([(leaf::Leaf(8), 8)]).unwrap();
        }
        let second = update.commit().await;
        assert!(!first.equivalent(&second));
        let (source, reader) = if scenario == "newer" {
            (second, first)
        } else {
            (first, second)
        };
        RELEASE.notify_one();
        let value = *source.compute(&Blocked).await.unwrap();
        drop(source);
        let again = *reader.compute(&Blocked).await.unwrap();
        println!("{value} {again} {}", CALLS.load(Ordering::Relaxed));
        return;
    }
    let mut a = Box::pin(first.compute(&Blocked));
    pending(a.as_mut()).await;
    STARTED.notified().await;

    let second = dice.updater().commit().await;
    assert!(first.equivalent(&second));
    let mut b = Box::pin(second.compute(&Blocked));
    pending(b.as_mut()).await;
    drop(a);
    drop(first);

    let result = match scenario.as_str() {
        "survivor" => {
            RELEASE.notify_one();
            *b.await.unwrap()
        }
        "retry" => {
            drop(b);
            STOPPED.notified().await;
            *second.compute(&Blocked).await.unwrap()
        }
        _ => panic!("unknown overlap scenario"),
    };
    let cached = *second.compute(&Blocked).await.unwrap();
    println!("{result} {cached} {}", CALLS.load(Ordering::Relaxed));
}
