namespace Lib;

public static class Greeting
{
    public static string Of(string name) => Shared.Prefix() + name;
}
