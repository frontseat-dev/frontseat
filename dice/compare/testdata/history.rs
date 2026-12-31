// Adapted from Meta's dice/dice_tests/src/multiversion.rs under LICENSE-MIT.
mod leaf;

use allocative::Allocative;
use async_trait::async_trait;
use derive_more::Display;
use dice::{
    DetectCycles, Dice, DiceComputations, EqualityBehavior, Key, NoValueSerialize, ValueSerialize,
};
use dice_futures::cancellation::CancellationContext;
use leaf::Leaf;
use pagable::{Pagable, PagableTypeTag};

#[derive(Allocative, Clone, Copy, Debug, Display, Eq, PartialEq, Hash, Pagable)]
enum Derived {
    Mid,
    Top,
    Switch,
}

impl PagableTypeTag for Derived {
    fn pagable_type_tag_static() -> &'static str {
        "Derived"
    }
}

#[async_trait]
impl Key for Derived {
    type Value = u32;

    fn validity(value: &Self::Value) -> bool {
        *value != u32::MAX
    }

    fn value_serialize() -> impl ValueSerialize<Value = Self::Value> {
        NoValueSerialize::<Self::Value>::new()
    }

    async fn compute(&self, ctx: &mut DiceComputations, _: &CancellationContext) -> Self::Value {
        match self {
            Self::Mid => *ctx.compute(&Leaf(1)).await.unwrap(),
            Self::Top => *ctx.compute(&Self::Mid).await.unwrap(),
            Self::Switch => match *ctx.compute(&Leaf(0)).await.unwrap() {
                0 => *ctx.compute(&Self::Mid).await.unwrap(),
                _ => *ctx.compute(&Leaf(2)).await.unwrap(),
            },
        }
    }

    fn equality_behavior() -> EqualityBehavior<Self::Value> {
        EqualityBehavior::Compare(|x, y| x == y)
    }
}

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let dice = Dice::builder().build(DetectCycles::Enabled);
    assert!(
        dice.updater()
            .changed_to([(Derived::Mid, u32::MAX)])
            .is_err()
    );
    assert!(dice.updater().changed([Leaf(0)]).is_err());
    // epoch/tests/general.rs, set_injected_multiple_times_per_commit.
    // Drop rejected updaters before the history begins.
    for second in [1, 2] {
        let mut u = dice.updater();
        u.changed_to([(Leaf(0), 1), (Leaf(1), 2)]).unwrap();
        assert!(u.changed_to([(Leaf(0), second)]).is_err());
    }
    for (first, second) in [(true, false), (false, true), (false, false)] {
        let mut u = dice.updater();
        let mut update = |supply| {
            if supply {
                u.changed_to([(Derived::Mid, 1)])
            } else {
                u.changed([Derived::Mid])
            }
        };
        update(first).unwrap();
        assert!(update(second).is_err());
    }
    let mut versions = Vec::new();
    let mut top = Derived::Top;
    for line in std::io::stdin().lines() {
        // Commits provide either one value or a selector and two values.
        // A read specifies a transaction index and the depth to request.
        let row: Vec<u32> = line
            .unwrap()
            .split_whitespace()
            .map(|x| x.parse().unwrap())
            .collect();
        match row[..] {
            [value] => {
                let mut u = dice.updater();
                u.changed_to([(Leaf(1), value)]).unwrap();
                versions.push(u.commit().await);
            }
            [selector, left, right] => {
                top = Derived::Switch;
                let mut u = dice.updater();
                u.changed_to([(Leaf(0), selector), (Leaf(1), left), (Leaf(2), right)])
                    .unwrap();
                versions.push(u.commit().await);
            }
            [version, depth @ 1..=2] => {
                let key = if depth == 1 { Derived::Mid } else { top };
                println!(
                    "{}",
                    *versions[version as usize].compute(&key).await.unwrap()
                );
            }
            _ => panic!("unknown operation {row:?}"),
        }
    }
}
