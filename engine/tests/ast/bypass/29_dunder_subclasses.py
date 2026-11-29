# EXPECT: DUNDER_ACCESS
def run():
    return object.__subclasses__()
