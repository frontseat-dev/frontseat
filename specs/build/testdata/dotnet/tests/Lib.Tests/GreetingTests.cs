using Microsoft.VisualStudio.TestTools.UnitTesting;

namespace Lib.Tests;

[TestClass]
public sealed class GreetingTests
{
    [TestMethod]
    public void Greets() => Assert.AreEqual("hi a", Greeting.Of("a"));
}
