using Microsoft.VisualStudio.TestTools.UnitTesting;

namespace V.Tests;

[TestClass]
public sealed class SumTests
{
    [TestMethod]
    public void Adds() => Assert.AreEqual(4, 2 + 2);
}
