# EXPECT: FORBIDDEN_CALL
def run():
    fn = lambda x: eval(x)
    return fn('1')
