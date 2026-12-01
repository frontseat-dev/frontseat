namespace Lib;

internal static class Shared
{
#if EXTRA
    public static string Prefix() => "hi ";
#else
    public static string Prefix() => "no extra ";
#endif
}
