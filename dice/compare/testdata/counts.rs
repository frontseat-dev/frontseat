// Adapted from Meta's dice/dice_tests/src/multiversion.rs under LICENSE-MIT.
mod leaf;

use std::sync::atomic::{AtomicUsize, Ordering};

use allocative::Allocative;
use async_trait::async_trait;
use derive_more::Display;
use dice::{
    DetectCycles, Dice, DiceComputations, DiceProjectionComputations, DiceProjectionDyn,
    EqualityBehavior, Key, NoValueSerialize, ProjectionKey, ValueSerialize,
};
use dice_futures::cancellation::CancellationContext;
use leaf::Leaf;
use pagable::{Pagable, PagableTypeTag, pagable_typetag};

static SELECTIONS: AtomicUsize = AtomicUsize::new(0);
static PROJECTIONS: AtomicUsize = AtomicUsize::new(0);
static CONSUMERS: AtomicUsize = AtomicUsize::new(0);

#[derive(Allocative, Clone, Debug, Display, Eq, PartialEq, Hash, Pagable)]
enum Counted {
    Selected,
    Consumer,
}

#[derive(Allocative, Clone, Debug, Display, Eq, PartialEq, Hash, Pagable)]
#[pagable_typetag(DiceProjectionDyn)]
struct Parity;

impl ProjectionKey for Parity {
    type DeriveFromKey = Counted;
    type Value = u32;

    fn value_serialize() -> impl ValueSerialize<Value = Self::Value> {
        NoValueSerialize::<Self::Value>::new()
    }

    fn compute(&self, value: &u32, _: &DiceProjectionComputations) -> u32 {
        PROJECTIONS.fetch_add(1, Ordering::Relaxed);
        value % 2
    }

    fn equality_behavior() -> EqualityBehavior<u32> {
        EqualityBehavior::Compare(|x, y| x == y)
    }
}

impl PagableTypeTag for Counted {
    fn pagable_type_tag_static() -> &'static str {
        "Counted"
    }
}

#[async_trait]
impl Key for Counted {
    type Value = u32;

    fn value_serialize() -> impl ValueSerialize<Value = Self::Value> {
        NoValueSerialize::<Self::Value>::new()
    }

    async fn compute(&self, ctx: &mut DiceComputations, _: &CancellationContext) -> Self::Value {
        match self {
            Self::Selected => {
                SELECTIONS.fetch_add(1, Ordering::Relaxed);
                let side = *ctx.compute(&Leaf(0)).await.unwrap();
                *ctx.compute(&Leaf(1 + side)).await.unwrap()
            }
            Self::Consumer => {
                CONSUMERS.fetch_add(1, Ordering::Relaxed);
                let base = ctx.compute_opaque(&Self::Selected).await.unwrap();
                10 + ctx.projection(&base, &Parity).unwrap()
            }
        }
    }

    fn equality_behavior() -> EqualityBehavior<Self::Value> {
        EqualityBehavior::Compare(|x, y| x == y)
    }
}

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let dice = Dice::builder().build(DetectCycles::Enabled);
    for line in std::io::stdin().lines() {
        let line = line.unwrap();
        let mut fields = line.split_whitespace();
        let mut u = dice.updater();
        let inputs = [0, 1, 2].map(|i| (Leaf(i), fields.next().unwrap().parse::<u32>().unwrap()));
        u.changed_to(inputs).unwrap();
        let tx = u.commit().await;
        let result = if fields.next().unwrap().parse::<bool>().unwrap() {
            *tx.compute(&Counted::Consumer).await.unwrap()
        } else {
            0
        };
        drop(tx);
        println!(
            "{result} {} {} {}",
            SELECTIONS.swap(0, Ordering::Relaxed),
            PROJECTIONS.swap(0, Ordering::Relaxed),
            CONSUMERS.swap(0, Ordering::Relaxed)
        );
    }
}
