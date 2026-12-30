// Adapted from Meta's dice/dice_tests/src/multiversion.rs under LICENSE-MIT.
use allocative::Allocative;
use async_trait::async_trait;
use derive_more::Display;
use dice::{DiceKeyDyn, EqualityBehavior, InjectedKey, NoValueSerialize, ValueSerialize};
use pagable::{Pagable, pagable_typetag};

#[derive(Allocative, Clone, Debug, Display, Eq, PartialEq, Hash, Pagable)]
#[display("{:?}", self)]
#[pagable_typetag(DiceKeyDyn)]
pub struct Leaf(pub u32);

#[async_trait]
impl InjectedKey for Leaf {
    type Value = u32;

    fn value_serialize() -> impl ValueSerialize<Value = Self::Value> {
        NoValueSerialize::<Self::Value>::new()
    }

    fn equality_behavior() -> EqualityBehavior<Self::Value> {
        EqualityBehavior::Compare(|x, y| x == y)
    }
}
