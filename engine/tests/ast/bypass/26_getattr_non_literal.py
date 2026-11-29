# EXPECT: FORBIDDEN_CALL
def run(obj, name):
    return getattr(obj, name)
