import idna


def encoded(name):
    return idna.encode(name).decode()
